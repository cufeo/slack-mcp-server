package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/mail"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/korotovsky/slack-mcp-server/pkg/provider"
	"github.com/korotovsky/slack-mcp-server/pkg/provider/edge"
	"github.com/mark3labs/mcp-go/mcp"
	"go.uber.org/zap"
)

const listsWriteEnv = "SLACK_MCP_LISTS_WRITE_TOOL"

var (
	listIDRe    = regexp.MustCompile(`^F[A-Z0-9]{8,}$`)
	listLinkRe  = regexp.MustCompile(`/lists/[A-Z0-9]+/(F[A-Z0-9]{8,})`)
	rowIDRe     = regexp.MustCompile(`^Rec[A-Z0-9]{8,}$`)
	userIDRe    = regexp.MustCompile(`^[UW][A-Z0-9]{6,}$`)
	channelIDRe = regexp.MustCompile(`^[CG][A-Z0-9]{6,}$`)
	dateRe      = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	phoneRe     = regexp.MustCompile(`^\+?[0-9][0-9 ()./-]{3,30}$`)
)

type ListsHandler struct {
	apiProvider  *provider.ApiProvider
	logger       *zap.Logger
	enabledTools []string
}

func NewListsHandler(apiProvider *provider.ApiProvider, logger *zap.Logger, enabledTools []string) *ListsHandler {
	return &ListsHandler{apiProvider: apiProvider, logger: logger, enabledTools: enabledTools}
}

// parseListID accepts a bare F… id or a Slack Lists link; the link's team id can itself contain F….
func parseListID(s string) (string, error) {
	s = strings.TrimSpace(s)
	if m := listLinkRe.FindStringSubmatch(s); m != nil {
		return m[1], nil
	}
	if listIDRe.MatchString(s) {
		return s, nil
	}
	return "", fmt.Errorf("list_id %q is not a List id (F…) or a Slack Lists link", s)
}

func (h *ListsHandler) userName(id string) string {
	if u, ok := h.apiProvider.ProvideUsersMap().Users[id]; ok && u.Name != "" {
		return "@" + u.Name
	}
	return id
}

func (h *ListsHandler) resolveUser(s string) (string, error) {
	s = strings.TrimSpace(s)
	if userIDRe.MatchString(s) {
		return s, nil
	}
	if id, ok := h.apiProvider.ProvideUsersMap().UsersInv[strings.TrimPrefix(s, "@")]; ok {
		return id, nil
	}
	return "", fmt.Errorf("unknown user %q: pass a user ID (U…) or a username", s)
}

func (h *ListsHandler) channelName(id string) string {
	if c, ok := h.apiProvider.ProvideChannelsMaps().Channels[id]; ok && c.Name != "" {
		return c.Name
	}
	return id
}

func (h *ListsHandler) resolveChannel(s string) (string, error) {
	s = strings.TrimSpace(s)
	if channelIDRe.MatchString(s) {
		return s, nil
	}
	if id, ok := h.apiProvider.ProvideChannelsMaps().ChannelsInv["#"+strings.TrimPrefix(s, "#")]; ok {
		return id, nil
	}
	return "", fmt.Errorf("unknown channel %q: pass a channel ID (C…) or #name", s)
}

// refs turns user and channel names into IDs for writes, and IDs into names for reads.
type refs struct {
	userID      func(string) (string, error)
	channelID   func(string) (string, error)
	userName    func(string) string
	channelName func(string) string
}

func (h *ListsHandler) refs() refs {
	return refs{userID: h.resolveUser, channelID: h.resolveChannel, userName: h.userName, channelName: h.channelName}
}

func (h *ListsHandler) ListsListHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	query := strings.ToLower(strings.TrimSpace(request.GetString("query", "")))
	limit := request.GetInt("limit", 50)

	var rows [][]string
	for page := 1; len(rows) < limit; page++ {
		files, pages, err := h.apiProvider.Slack().ListsList(ctx, page, 100)
		if err != nil {
			return nil, fmt.Errorf("failed to list Slack Lists: %v", err)
		}
		for _, f := range files {
			if query != "" && !strings.Contains(strings.ToLower(f.Title), query) {
				continue
			}
			rows = append(rows, []string{f.ID, f.Title, h.userName(f.User), formatUnixTs(f.Created), strconv.Itoa(f.ListLimits.RowCount), f.Permalink})
			if len(rows) >= limit {
				break
			}
		}
		if page >= pages {
			break
		}
	}
	return mcp.NewToolResultText(writeCSV([]string{"ListID", "Title", "Owner", "Created", "Items", "Permalink"}, rows)), nil
}

func (h *ListsHandler) ListsItemsReadHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	listID, err := parseListID(request.GetString("list_id", ""))
	if err != nil {
		return nil, err
	}
	limit := request.GetInt("limit", 100)
	info, err := h.apiProvider.Slack().ListsInfo(ctx, listID)
	if err != nil {
		return nil, fmt.Errorf("failed to read List %s: %v", listID, err)
	}
	resp, err := h.apiProvider.Slack().ListsRecordsList(ctx, listID, limit, request.GetString("cursor", ""))
	if err != nil {
		return nil, fmt.Errorf("failed to read items of List %s: %v", listID, err)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "List: %s (%s)\n\nColumns:\n%s\nItems:\n%s", info.Title, listID,
		schemaCSV(gridSchema(info), gridView(info)), recordsCSV(gridSchema(info), resp.Records, h.refs()))
	if next := resp.ResponseMetadata.NextCursor; next != "" {
		fmt.Fprintf(&b, "\nnext_cursor: %s\n", next)
	}
	return mcp.NewToolResultText(b.String()), nil
}

func (h *ListsHandler) ListsItemAddHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	listID, schema, fields, err := h.writePreamble(ctx, request)
	if err != nil {
		return nil, err
	}
	cells, err := buildCells(schema, fields, "", h.refs())
	if err != nil {
		return nil, err
	}
	rec, err := h.apiProvider.Slack().ListsRecordsCreate(ctx, listID, cells)
	if err != nil {
		return nil, fmt.Errorf("failed to add an item to List %s: %v", listID, err)
	}
	return mcp.NewToolResultText(fmt.Sprintf("Added item %s to List %s", rec.ID, listID)), nil
}

func (h *ListsHandler) ListsItemUpdateHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rowID := strings.TrimSpace(request.GetString("row_id", ""))
	if !rowIDRe.MatchString(rowID) {
		return nil, fmt.Errorf("row_id %q is not an item id (Rec…); read it from lists_items_read", rowID)
	}
	listID, schema, fields, err := h.writePreamble(ctx, request)
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, errors.New("fields is empty: name at least one column to change")
	}
	cells, err := buildCells(schema, fields, rowID, h.refs())
	if err != nil {
		return nil, err
	}
	if err := h.apiProvider.Slack().ListsCellsUpdate(ctx, listID, cells); err != nil {
		return nil, fmt.Errorf("failed to update item %s in List %s: %v", rowID, listID, err)
	}
	return mcp.NewToolResultText(fmt.Sprintf("Updated %d field(s) of item %s in List %s", len(cells), rowID, listID)), nil
}

func (h *ListsHandler) ListsItemDeleteHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	listID, err := h.writableList(request)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, id := range strings.Split(request.GetString("row_ids", ""), ",") {
		if id = strings.TrimSpace(id); id == "" {
			continue
		}
		if !rowIDRe.MatchString(id) {
			return nil, fmt.Errorf("row id %q is not an item id (Rec…)", id)
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, errors.New("row_ids is empty")
	}
	if err := h.apiProvider.Slack().ListsRecordsDelete(ctx, listID, ids); err != nil {
		return nil, fmt.Errorf("failed to delete items from List %s: %v", listID, err)
	}
	return mcp.NewToolResultText(fmt.Sprintf("Deleted %d item(s) from List %s", len(ids), listID)), nil
}

func (h *ListsHandler) ListsCreateHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	on, config := listsWriteConfig(h.enabledTools)
	if !on {
		return nil, writeDisabledErr()
	}
	if config != "true" && config != "1" && !strings.HasPrefix(config, "!") {
		return nil, fmt.Errorf("%s allows writes to named Lists only, so creating a List is not allowed", listsWriteEnv)
	}
	name := strings.TrimSpace(request.GetString("name", ""))
	if name == "" {
		return nil, errors.New("name is required")
	}
	f, err := h.apiProvider.Slack().ListsCreate(ctx, name, request.GetBool("todo", false))
	if err != nil && f.ID != "" {
		// The List exists; failing the call would make a retry create a second one.
		return mcp.NewToolResultText(fmt.Sprintf("Created List %s (%s): %s, but adding the to-do columns failed: %v", f.Title, f.ID, f.Permalink, err)), nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to create List: %v", err)
	}
	return mcp.NewToolResultText(fmt.Sprintf("Created List %s (%s), private to you: %s", f.Title, f.ID, f.Permalink)), nil
}

func (h *ListsHandler) ListsColumnAddHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	listID, err := h.writableList(request)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(request.GetString("name", ""))
	if name == "" {
		return nil, errors.New("name is required")
	}
	typ, multi, err := columnType(request.GetString("type", ""))
	if err != nil {
		return nil, err
	}
	labels, multiple, err := optionArgs(request)
	if err != nil {
		return nil, err
	}
	if multi && multiple == nil {
		multiple = &multi
	}
	opts, err := columnOptions(typ, nil, labels, multiple)
	if err != nil {
		return nil, err
	}
	info, err := h.apiProvider.Slack().ListsInfo(ctx, listID)
	if err != nil {
		return nil, fmt.Errorf("failed to read List %s: %v", listID, err)
	}
	if err := columnNameFree(info.ListMetadata.Schema, name, ""); err != nil {
		return nil, err
	}
	f, err := h.apiProvider.Slack().ListsColumnsCreate(ctx, listID, name, typ, opts)
	if err != nil {
		return nil, fmt.Errorf("failed to add column %q to List %s: %v", name, listID, err)
	}
	col, err := findColumn(f.ListMetadata.Schema, name)
	if err != nil {
		return mcp.NewToolResultText(fmt.Sprintf("Added column %q (%s) to List %s", name, typ, listID)), nil
	}
	return mcp.NewToolResultText(fmt.Sprintf("Added column %q (%s) to List %s.\n\nColumns:\n%s", col.Name, col.Type, listID, schemaCSV(gridSchema(f), gridView(f)))), nil
}

func (h *ListsHandler) ListsColumnUpdateHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	listID, err := h.writableList(request)
	if err != nil {
		return nil, err
	}
	newName := strings.TrimSpace(request.GetString("name", ""))
	typ, multi := "", false
	if t := request.GetString("type", ""); strings.TrimSpace(t) != "" {
		if typ, multi, err = columnType(t); err != nil {
			return nil, err
		}
	}
	labels, multiple, err := optionArgs(request)
	if err != nil {
		return nil, err
	}
	if multi && multiple == nil {
		multiple = &multi
	}
	position, wrap, err := viewArgs(request)
	if err != nil {
		return nil, err
	}
	if newName == "" && typ == "" && labels == nil && multiple == nil && position == nil && wrap == nil {
		return nil, errors.New("nothing to change: give name, type, options, multiple, position or wrap")
	}
	info, err := h.apiProvider.Slack().ListsInfo(ctx, listID)
	if err != nil {
		return nil, fmt.Errorf("failed to read List %s: %v", listID, err)
	}
	schema := info.ListMetadata.Schema
	col, err := findColumn(schema, request.GetString("column", ""))
	if err != nil {
		return nil, err
	}
	if newName != "" {
		if err := columnNameFree(schema, newName, col.ID); err != nil {
			return nil, err
		}
	}
	if typ == col.Type {
		typ = ""
	}
	var opts map[string]any
	if labels != nil || multiple != nil {
		effType, existing := col.Type, col.Options
		if typ != "" {
			effType, existing = typ, nil
		}
		if opts, err = columnOptions(effType, existing, labels, multiple); err != nil {
			return nil, err
		}
	}
	changes, err := viewColumnChanges(info, col, position, wrap)
	if err != nil {
		return nil, err
	}
	f := info
	if newName != "" || typ != "" || opts != nil {
		if f, err = h.apiProvider.Slack().ListsColumnsUpdate(ctx, listID, col.Key, newName, typ, opts); err != nil {
			return nil, fmt.Errorf("failed to update column %q in List %s: %v", col.Name, listID, err)
		}
	}
	view := gridView(info)
	for _, c := range changes {
		if f, err = h.apiProvider.Slack().ListsViewsUpdateColumn(ctx, listID, view.ID, c); err != nil {
			return nil, fmt.Errorf("failed to change column %q in the %q view of List %s: %v", col.Name, view.Name, listID, err)
		}
	}
	return mcp.NewToolResultText(fmt.Sprintf("Updated column %q in List %s.\n\nColumns, in grid order:\n%s", col.Name, listID, schemaCSV(gridSchema(f), gridView(f)))), nil
}

// viewArgs reads position (1 = first column of the grid) and wrap; nil when absent.
func viewArgs(request mcp.CallToolRequest) (*int, *bool, error) {
	args := request.GetArguments()
	var position *int
	if v, ok := args["position"]; ok && v != nil {
		ns, err := asNumbers(v)
		if err != nil || len(ns) != 1 || ns[0] != float64(int(ns[0])) {
			return nil, nil, fmt.Errorf("position must be a whole number, got %v", v)
		}
		n := int(ns[0])
		position = &n
	}
	var wrap *bool
	if v, ok := args["wrap"]; ok && v != nil {
		b, err := asBool(v)
		if err != nil {
			return nil, nil, fmt.Errorf("wrap: %v", err)
		}
		wrap = &b
	}
	return position, wrap, nil
}

// gridView is the view the List opens in: its system All items view, else its first table view.
func gridView(f edge.ListFile) *edge.ListView {
	views := f.ListMetadata.Views
	for i := range views {
		if views[i].IsAllItemsView {
			return &views[i]
		}
	}
	for i := range views {
		if views[i].Type == "table" {
			return &views[i]
		}
	}
	return nil
}

func sortedViewColumns(v *edge.ListView) []edge.ListViewColumn {
	if v == nil {
		return nil
	}
	cols := slices.Clone(v.Columns)
	slices.SortStableFunc(cols, func(a, b edge.ListViewColumn) int { return strings.Compare(a.Position, b.Position) })
	return cols
}

// gridSchema orders the schema as the grid shows it; columns the view does not place go last.
func gridSchema(f edge.ListFile) []edge.ListColumn {
	schema := f.ListMetadata.Schema
	rank := map[string]int{}
	for i, c := range sortedViewColumns(gridView(f)) {
		rank[c.ID] = i
	}
	out := slices.Clone(schema)
	slices.SortStableFunc(out, func(a, b edge.ListColumn) int {
		ra, oka := rank[a.ID]
		rb, okb := rank[b.ID]
		switch {
		case oka && okb:
			return ra - rb
		case oka:
			return -1
		case okb:
			return 1
		}
		return 0
	})
	return out
}

// viewColumnChanges turns position and wrap into lists.views.update column payloads.
// Slack moves a column by the 0-based index it should take among the view's columns.
func viewColumnChanges(f edge.ListFile, col edge.ListColumn, position *int, wrap *bool) ([]map[string]any, error) {
	if position == nil && wrap == nil {
		return nil, nil
	}
	cols := sortedViewColumns(gridView(f))
	at := slices.IndexFunc(cols, func(c edge.ListViewColumn) bool { return c.ID == col.ID })
	if at < 0 {
		return nil, fmt.Errorf("column %q is not in the List's grid view", col.Name)
	}
	var out []map[string]any
	if position != nil {
		switch {
		case col.IsPrimary:
			return nil, fmt.Errorf("column %q is the primary column; it always stays first", col.Name)
		case *position == 1:
			return nil, fmt.Errorf("the first place belongs to the primary column; give a position between 2 and %d", len(cols))
		case *position < 1 || *position > len(cols):
			return nil, fmt.Errorf("position must be between 2 and %d", len(cols))
		case *position-1 != at:
			out = append(out, map[string]any{"key": col.Key, "position": *position - 1})
		}
	}
	if wrap != nil {
		out = append(out, map[string]any{"key": col.Key, "should_wrap_text": *wrap})
	}
	return out, nil
}

func (h *ListsHandler) ListsColumnDeleteHandler(ctx context.Context, request mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	listID, err := h.writableList(request)
	if err != nil {
		return nil, err
	}
	info, err := h.apiProvider.Slack().ListsInfo(ctx, listID)
	if err != nil {
		return nil, fmt.Errorf("failed to read List %s: %v", listID, err)
	}
	col, err := columnToDelete(info.ListMetadata.Schema, request.GetString("column", ""))
	if err != nil {
		return nil, err
	}
	if err := h.apiProvider.Slack().ListsColumnsDelete(ctx, listID, col.Key); err != nil {
		return nil, fmt.Errorf("failed to delete column %q from List %s: %v", col.Name, listID, err)
	}
	return mcp.NewToolResultText(fmt.Sprintf("Deleted column %q and its values from List %s", col.Name, listID)), nil
}

var columnTypeAliases = map[string]struct {
	typ   string
	multi bool
}{
	"person": {"user", false}, "people": {"user", true}, "url": {"link", false},
	"multi_select": {"select", true}, "multiselect": {"select", true}, "single_select": {"select", false},
}

// columnType maps a requested type onto Slack's name for it; Slack rejects names it does not know.
func columnType(s string) (string, bool, error) {
	t := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(s)), "-", "_")
	if t == "" {
		return "", false, errors.New("type is required: text, number, select, date, user, checkbox, link, email, phone, channel, rating or attachment")
	}
	if a, ok := columnTypeAliases[t]; ok {
		return a.typ, a.multi, nil
	}
	return t, false, nil
}

// optionArgs reads options (nil when absent, empty to remove every choice) and multiple (nil when absent).
func optionArgs(request mcp.CallToolRequest) ([]string, *bool, error) {
	args := request.GetArguments()
	var labels []string
	if v, ok := args["options"]; ok && v != nil {
		ls, err := asStrings(v)
		if err != nil {
			return nil, nil, fmt.Errorf("options: %v", err)
		}
		labels = ls
	}
	var multiple *bool
	if v, ok := args["multiple"]; ok && v != nil {
		b, err := asBool(v)
		if err != nil {
			return nil, nil, fmt.Errorf("multiple: %v", err)
		}
		multiple = &b
	}
	return labels, multiple, nil
}

var choiceColors = []string{"gray", "blue", "green", "purple", "orange", "pink", "cyan", "indigo", "brown", "yellow", "red"}

// columnOptions builds the whole options object a column will have; nil means leave options alone.
// existing is the column's current options when its type stays; labels, when non-nil, become the select's choices.
func columnOptions(typ string, existing *edge.ListColumnOptions, labels []string, multiple *bool) (map[string]any, error) {
	if labels == nil && multiple == nil {
		return nil, nil
	}
	opts := map[string]any{}
	if existing != nil {
		opts = maps.Clone(existing.Raw)
		if opts == nil {
			opts = map[string]any{}
		}
	}
	isSelect := typ == "select"
	if labels != nil {
		if !isSelect {
			return nil, fmt.Errorf("options set the choices of a select column, not a %s column", typ)
		}
		var old []edge.ListChoice
		if existing != nil {
			old = existing.Choices
		}
		choices, err := mergeChoices(old, labels)
		if err != nil {
			return nil, err
		}
		opts["choices"] = choices
		kept := map[string]bool{}
		for _, c := range choices {
			kept[c["value"].(string)] = true
		}
		if d, ok := opts["default_value"].(string); ok && !kept[d] {
			delete(opts, "default_value")
			delete(opts, "default_value_typed")
		}
	}
	if multiple != nil {
		switch typ {
		case "select":
			opts["format"] = map[bool]string{true: "multi_select", false: "single_select"}[*multiple]
		case "user", "channel", "todo_assignee", "assignee":
			opts["format"] = map[bool]string{true: "multi_entity", false: "single_entity"}[*multiple]
		default:
			return nil, fmt.Errorf("multiple applies to select, person and channel columns, not %s", typ)
		}
	}
	return opts, nil
}

// mergeChoices keeps the value and colour of every label that already exists.
func mergeChoices(old []edge.ListChoice, labels []string) ([]map[string]any, error) {
	used := map[string]bool{}
	for _, c := range old {
		used[c.Color] = true
	}
	seen := map[string]bool{}
	out := []map[string]any{}
	for _, l := range labels {
		l = strings.TrimSpace(l)
		if l == "" || seen[strings.ToLower(l)] {
			continue
		}
		seen[strings.ToLower(l)] = true
		if i := slices.IndexFunc(old, func(c edge.ListChoice) bool { return strings.EqualFold(c.Label, l) }); i >= 0 {
			out = append(out, map[string]any{"value": old[i].Value, "label": l, "color": old[i].Color})
			continue
		}
		v, err := newOptionValue()
		if err != nil {
			return nil, err
		}
		color := choiceColors[len(out)%len(choiceColors)]
		for _, c := range choiceColors {
			if !used[c] {
				color = c
				break
			}
		}
		used[color] = true
		out = append(out, map[string]any{"value": v, "label": l, "color": color})
	}
	return out, nil
}

// newOptionValue makes a choice value the way the Slack web client does: Opt and 8 of [A-Z0-9].
func newOptionValue() (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return "Opt" + string(b), nil
}

// columnNameFree rejects a name another column already has, since writes find columns by name.
func columnNameFree(schema []edge.ListColumn, name, exceptID string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("name is required")
	}
	for _, c := range schema {
		if c.ID != exceptID && strings.EqualFold(c.Name, strings.TrimSpace(name)) {
			return fmt.Errorf("this List already has a column named %q", c.Name)
		}
	}
	return nil
}

func columnToDelete(schema []edge.ListColumn, ref string) (edge.ListColumn, error) {
	col, err := findColumn(schema, ref)
	if err != nil {
		return col, err
	}
	if col.IsPrimary {
		return col, fmt.Errorf("%q is the List's primary column, which Slack does not let you delete; rename it instead", col.Name)
	}
	return col, nil
}

var listsWriteTools = []string{"lists_item_add", "lists_item_update", "lists_item_delete", "lists_create",
	"lists_column_add", "lists_column_update", "lists_column_delete"}

// listsWriteConfig reports whether Lists writes are on and the allowlist config they run under.
func listsWriteConfig(enabledTools []string) (bool, string) {
	env := strings.TrimSpace(os.Getenv(listsWriteEnv))
	switch strings.ToLower(env) {
	case "false", "0", "no", "off":
		return false, ""
	case "":
		for _, t := range enabledTools {
			if slices.Contains(listsWriteTools, t) {
				return true, "true"
			}
		}
		return false, ""
	}
	return true, env
}

// ListsWritesOn decides whether the Lists write tools are registered at all.
func ListsWritesOn(enabledTools []string) bool {
	on, _ := listsWriteConfig(enabledTools)
	return on
}

func writeDisabledErr() error {
	return fmt.Errorf("Slack Lists writes are disabled; set %s to true, or to a comma-separated list of List ids to allow only those (prefix with ! to exclude)", listsWriteEnv)
}

func (h *ListsHandler) writableList(request mcp.CallToolRequest) (string, error) {
	on, config := listsWriteConfig(h.enabledTools)
	if !on {
		return "", writeDisabledErr()
	}
	listID, err := parseListID(request.GetString("list_id", ""))
	if err != nil {
		return "", err
	}
	if !isChannelAllowedForConfig(listID, config) {
		return "", fmt.Errorf("writes to List %s are not allowed by %s", listID, listsWriteEnv)
	}
	return listID, nil
}

func (h *ListsHandler) writePreamble(ctx context.Context, request mcp.CallToolRequest) (string, []edge.ListColumn, map[string]any, error) {
	listID, err := h.writableList(request)
	if err != nil {
		return "", nil, nil, err
	}
	fields, err := fieldsArg(request.GetArguments()["fields"])
	if err != nil {
		return "", nil, nil, err
	}
	info, err := h.apiProvider.Slack().ListsInfo(ctx, listID)
	if err != nil {
		return "", nil, nil, fmt.Errorf("failed to read List %s: %v", listID, err)
	}
	return listID, info.ListMetadata.Schema, fields, nil
}

// fieldsArg takes the fields object as sent, or as a JSON string from clients that stringify objects.
func fieldsArg(v any) (map[string]any, error) {
	switch f := v.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		return f, nil
	case string:
		m := map[string]any{}
		if strings.TrimSpace(f) == "" {
			return m, nil
		}
		if err := json.Unmarshal([]byte(f), &m); err != nil {
			return nil, fmt.Errorf("fields must be a JSON object of column name to value: %v", err)
		}
		return m, nil
	}
	return nil, fmt.Errorf("fields must be an object of column name to value, got %T", v)
}

func findColumn(schema []edge.ListColumn, ref string) (edge.ListColumn, error) {
	ref = strings.TrimSpace(ref)
	for _, c := range schema {
		if c.ID == ref || c.Key == ref || strings.EqualFold(c.Name, ref) {
			return c, nil
		}
	}
	names := make([]string, 0, len(schema))
	for _, c := range schema {
		names = append(names, c.Name)
	}
	return edge.ListColumn{}, fmt.Errorf("no column %q in this List; columns are: %s", ref, strings.Join(names, ", "))
}

// buildCells turns {"Column name": value} into typed cells; rowID is empty for a new item.
func buildCells(schema []edge.ListColumn, fields map[string]any, rowID string, r refs) ([]edge.ListCell, error) {
	cells := make([]edge.ListCell, 0, len(fields))
	for ref, v := range fields {
		col, err := findColumn(schema, ref)
		if err != nil {
			return nil, err
		}
		key, val, err := cellValue(col, v, r)
		if err != nil {
			return nil, fmt.Errorf("column %q: %v", col.Name, err)
		}
		cell := edge.ListCell{"column_id": col.ID, key: val}
		if rowID != "" {
			cell["row_id"] = rowID
		}
		cells = append(cells, cell)
	}
	return cells, nil
}

// cellValue maps a plain value onto the typed key the column's type stores; nil clears the cell.
func cellValue(col edge.ListColumn, v any, r refs) (string, any, error) {
	switch col.Type {
	case "text":
		s, err := asString(v)
		if err != nil {
			return "", nil, err
		}
		return "rich_text", markdownToRichText(s), nil
	case "checkbox", "todo_completed":
		b, err := asBool(v)
		return "checkbox", b, err
	case "user", "todo_assignee":
		names, err := asStrings(v)
		if err != nil {
			return "", nil, err
		}
		ids := make([]string, 0, len(names))
		for _, n := range names {
			id, err := r.userID(n)
			if err != nil {
				return "", nil, err
			}
			ids = append(ids, id)
		}
		return "user", ids, nil
	case "date", "todo_due_date":
		ds, err := asStrings(v)
		if err != nil {
			return "", nil, err
		}
		for _, d := range ds {
			if !dateRe.MatchString(d) {
				return "", nil, fmt.Errorf("date %q must be YYYY-MM-DD", d)
			}
			if _, err := time.Parse("2006-01-02", d); err != nil {
				return "", nil, fmt.Errorf("date %q is not a real date", d)
			}
		}
		return "date", ds, nil
	case "select":
		labels, err := asStrings(v)
		if err != nil {
			return "", nil, err
		}
		vals := make([]string, 0, len(labels))
		for _, l := range labels {
			val, err := choiceValue(col, l)
			if err != nil {
				return "", nil, err
			}
			vals = append(vals, val)
		}
		return "select", vals, nil
	case "number", "rating":
		ns, err := asNumbers(v)
		return col.Type, ns, err
	case "link":
		items, ok := v.([]any)
		if !ok {
			items = []any{v}
		}
		links := []any{}
		for _, it := range items {
			l, err := asLink(it)
			if err != nil {
				return "", nil, err
			}
			if l != nil {
				links = append(links, l)
			}
		}
		return "link", links, nil
	case "email":
		ss, err := asOne(v)
		for _, e := range ss {
			if a, perr := mail.ParseAddress(e); perr != nil || a.Address != e {
				return "", nil, fmt.Errorf("%q is not an email address", e)
			}
		}
		return "email", ss, err
	case "phone":
		ss, err := asOne(v)
		for _, p := range ss {
			if !phoneRe.MatchString(p) {
				return "", nil, fmt.Errorf("%q is not a phone number", p)
			}
		}
		return "phone", ss, err
	case "channel":
		names, err := asStrings(v)
		if err != nil {
			return "", nil, err
		}
		ids := make([]string, 0, len(names))
		for _, n := range names {
			id, err := r.channelID(n)
			if err != nil {
				return "", nil, err
			}
			ids = append(ids, id)
		}
		return "channel", ids, nil
	}
	return "", nil, fmt.Errorf("writing %s columns is not supported", col.Type)
}

func asOne(v any) ([]string, error) {
	ss, err := asStrings(v)
	if err == nil && len(ss) > 1 {
		return nil, fmt.Errorf("this column holds one value, got %d", len(ss))
	}
	return ss, err
}

// asLink takes a URL, [shown text](URL), or {"url": …, "name": shown text}; nil or "" clears.
func asLink(v any) (map[string]any, error) {
	var u, name string
	switch x := v.(type) {
	case nil:
		return nil, nil
	case string:
		u = x
		if m := mdLinkRe.FindStringSubmatch(strings.TrimSpace(x)); m != nil && len(m[0]) == len(strings.TrimSpace(x)) {
			u, name = m[2], m[1]
		}
	case map[string]any:
		s, _ := x["url"].(string)
		n, _ := x["name"].(string)
		u, name = s, strings.TrimSpace(n)
		if strings.TrimSpace(u) == "" {
			return nil, errors.New(`a link object needs "url"`)
		}
	default:
		return nil, fmt.Errorf(`expected a URL or {"url": …, "name": …}, got %T`, v)
	}
	if u = strings.TrimSpace(u); u == "" {
		return nil, nil
	}
	if p, err := url.Parse(u); err != nil || p.Scheme == "" || p.Host == "" {
		return nil, fmt.Errorf("%q is not a full URL (https://…)", u)
	}
	l := map[string]any{"original_url": u, "display_as_url": name == ""}
	if name != "" {
		l["display_name"] = name
	}
	return l, nil
}

func choiceValue(col edge.ListColumn, s string) (string, error) {
	var labels []string
	if col.Options != nil {
		for _, c := range col.Options.Choices {
			if c.Value == s || strings.EqualFold(c.Label, s) {
				return c.Value, nil
			}
			labels = append(labels, c.Label)
		}
	}
	return "", fmt.Errorf("%q is not an option; options are: %s", s, strings.Join(labels, ", "))
}

func asString(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "", nil
	case string:
		return x, nil
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64), nil
	case bool:
		return strconv.FormatBool(x), nil
	}
	return "", fmt.Errorf("expected text, got %T", v)
}

func asBool(v any) (bool, error) {
	switch x := v.(type) {
	case nil:
		return false, nil
	case bool:
		return x, nil
	case string:
		b, err := strconv.ParseBool(strings.TrimSpace(x))
		if err != nil {
			return false, fmt.Errorf("expected true or false, got %q", x)
		}
		return b, nil
	}
	return false, fmt.Errorf("expected true or false, got %T", v)
}

// asStrings accepts a string (comma-separated for several), an array of strings, or nil for none.
func asStrings(v any) ([]string, error) {
	out := []string{}
	switch x := v.(type) {
	case nil:
	case string:
		for _, p := range strings.Split(x, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	case []any:
		for _, e := range x {
			s, ok := e.(string)
			if !ok {
				return nil, fmt.Errorf("expected strings, got %T", e)
			}
			if s = strings.TrimSpace(s); s != "" {
				out = append(out, s)
			}
		}
	default:
		return nil, fmt.Errorf("expected a string or a list of strings, got %T", v)
	}
	return out, nil
}

func asNumbers(v any) ([]float64, error) {
	switch x := v.(type) {
	case nil:
		return []float64{}, nil
	case []any:
		out := make([]float64, 0, len(x))
		for _, e := range x {
			n, err := asNumbers(e)
			if err != nil {
				return nil, err
			}
			out = append(out, n...)
		}
		return out, nil
	case float64:
		return []float64{x}, nil
	case string:
		if strings.TrimSpace(x) == "" {
			return []float64{}, nil
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return nil, fmt.Errorf("expected a number, got %q", x)
		}
		return []float64{n}, nil
	}
	return nil, fmt.Errorf("expected a number, got %T", v)
}

func schemaCSV(schema []edge.ListColumn, view *edge.ListView) string {
	wrapped := map[string]bool{}
	if view != nil {
		for _, c := range view.Columns {
			wrapped[c.ID] = c.ShouldWrapText != nil && *c.ShouldWrapText
		}
	}
	rows := make([][]string, 0, len(schema))
	for _, c := range schema {
		var opts []string
		if c.Options != nil {
			for _, ch := range c.Options.Choices {
				opts = append(opts, ch.Label)
			}
		}
		multiple := ""
		if c.Options != nil && c.Options.Format != "" {
			multiple = strconv.FormatBool(strings.HasPrefix(c.Options.Format, "multi"))
		}
		rows = append(rows, []string{c.Name, c.Type, strings.Join(opts, "|"), multiple, strconv.FormatBool(wrapped[c.ID])})
	}
	return writeCSV([]string{"Column", "Type", "Options", "Multiple", "Wrap"}, rows)
}

func recordsCSV(schema []edge.ListColumn, records []edge.ListRecord, rs refs) string {
	header := []string{"RowID"}
	for _, c := range schema {
		header = append(header, c.Name)
	}
	rows := make([][]string, 0, len(records))
	for _, r := range records {
		byCol := make(map[string]edge.ListField, len(r.Fields))
		for _, f := range r.Fields {
			byCol[f.ColumnID] = f
		}
		row := []string{r.ID}
		for _, c := range schema {
			f, ok := byCol[c.ID]
			if !ok {
				row = append(row, "")
				continue
			}
			row = append(row, fieldText(c, f, rs))
		}
		rows = append(rows, row)
	}
	return writeCSV(header, rows)
}

func fieldText(col edge.ListColumn, f edge.ListField, r refs) string {
	switch {
	case len(f.RichText) > 0:
		return richTextToMarkdown(f.RichText)
	case f.Checkbox != nil:
		return strconv.FormatBool(*f.Checkbox)
	case f.User != nil:
		names := make([]string, len(f.User))
		for i, u := range f.User {
			names[i] = r.userName(u)
		}
		return strings.Join(names, ", ")
	case f.Select != nil:
		labels := make([]string, len(f.Select))
		for i, v := range f.Select {
			labels[i] = v
			if col.Options != nil {
				for _, ch := range col.Options.Choices {
					if ch.Value == v {
						labels[i] = ch.Label
					}
				}
			}
		}
		return strings.Join(labels, ", ")
	case f.Date != nil:
		return strings.Join(f.Date, ", ")
	case f.Number != nil:
		return joinNumbers(f.Number)
	case f.Rating != nil:
		return joinNumbers(f.Rating)
	case f.Message != nil:
		urls := make([]string, len(f.Message))
		for i, m := range f.Message {
			urls[i] = m.Value
		}
		return strings.Join(urls, ", ")
	case f.Link != nil:
		links := make([]string, len(f.Link))
		for i, l := range f.Link {
			links[i] = l.OriginalURL
			if l.DisplayName != "" {
				links[i] = l.DisplayName + " <" + l.OriginalURL + ">"
			}
		}
		return strings.Join(links, ", ")
	case f.Email != nil:
		return strings.Join(f.Email, ", ")
	case f.Phone != nil:
		return strings.Join(f.Phone, ", ")
	case f.Channel != nil:
		names := make([]string, len(f.Channel))
		for i, c := range f.Channel {
			names[i] = r.channelName(c)
		}
		return strings.Join(names, ", ")
	case f.Text != "":
		return f.Text
	}
	var s string
	if json.Unmarshal(f.Value, &s) == nil {
		return s
	}
	return string(f.Value)
}

func joinNumbers(ns []float64) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = strconv.FormatFloat(n, 'f', -1, 64)
	}
	return strings.Join(parts, ", ")
}

func writeCSV(header []string, rows [][]string) string {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write(header)
	_ = w.WriteAll(rows)
	return buf.String()
}
