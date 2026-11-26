package handler

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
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
	listIDRe   = regexp.MustCompile(`^F[A-Z0-9]{8,}$`)
	listLinkRe = regexp.MustCompile(`/lists/[A-Z0-9]+/(F[A-Z0-9]{8,})`)
	rowIDRe    = regexp.MustCompile(`^Rec[A-Z0-9]{8,}$`)
	userIDRe   = regexp.MustCompile(`^[UW][A-Z0-9]{6,}$`)
	dateRe     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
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
		schemaCSV(info.ListMetadata.Schema), recordsCSV(info.ListMetadata.Schema, resp.Records, h.userName))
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
	cells, err := buildCells(schema, fields, "", h.resolveUser)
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
	cells, err := buildCells(schema, fields, rowID, h.resolveUser)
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

var listsWriteTools = []string{"lists_item_add", "lists_item_update", "lists_item_delete", "lists_create"}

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
func buildCells(schema []edge.ListColumn, fields map[string]any, rowID string, resolveUser func(string) (string, error)) ([]edge.ListCell, error) {
	cells := make([]edge.ListCell, 0, len(fields))
	for ref, v := range fields {
		col, err := findColumn(schema, ref)
		if err != nil {
			return nil, err
		}
		key, val, err := cellValue(col, v, resolveUser)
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
func cellValue(col edge.ListColumn, v any, resolveUser func(string) (string, error)) (string, any, error) {
	switch col.Type {
	case "text":
		s, err := asString(v)
		if err != nil {
			return "", nil, err
		}
		return "rich_text", richText(s), nil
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
			id, err := resolveUser(n)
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
	}
	return "", nil, fmt.Errorf("writing %s columns is not supported yet", col.Type)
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

func richText(s string) []any {
	if s == "" {
		return []any{}
	}
	return []any{map[string]any{
		"type": "rich_text",
		"elements": []any{map[string]any{
			"type":     "rich_text_section",
			"elements": []any{map[string]any{"type": "text", "text": s}},
		}},
	}}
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

func schemaCSV(schema []edge.ListColumn) string {
	rows := make([][]string, 0, len(schema))
	for _, c := range schema {
		var opts []string
		if c.Options != nil {
			for _, ch := range c.Options.Choices {
				opts = append(opts, ch.Label)
			}
		}
		rows = append(rows, []string{c.Name, c.Type, strings.Join(opts, "|")})
	}
	return writeCSV([]string{"Column", "Type", "Options"}, rows)
}

func recordsCSV(schema []edge.ListColumn, records []edge.ListRecord, userName func(string) string) string {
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
			row = append(row, fieldText(c, f, userName))
		}
		rows = append(rows, row)
	}
	return writeCSV(header, rows)
}

func fieldText(col edge.ListColumn, f edge.ListField, userName func(string) string) string {
	switch {
	case f.Checkbox != nil:
		return strconv.FormatBool(*f.Checkbox)
	case f.User != nil:
		names := make([]string, len(f.User))
		for i, u := range f.User {
			names[i] = userName(u)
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
