package handler

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"testing"

	"github.com/korotovsky/slack-mcp-server/pkg/provider/edge"
	"github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var testSchema = []edge.ListColumn{
	{ID: "Col0CN4FCPTBJ", Name: "Name", Key: "name", Type: "text", IsPrimary: true},
	{ID: "Col00", Name: "Completed", Key: "todo_completed", Type: "todo_completed"},
	{ID: "Col01", Name: "Assignee", Key: "todo_assignee", Type: "todo_assignee"},
	{ID: "Col02", Name: "Due Date", Key: "todo_due_date", Type: "todo_due_date"},
	{ID: "Col0CLUNU1GJK", Name: "Status", Key: "Col0CM4RDG5HB", Type: "select", Options: &edge.ListColumnOptions{
		Choices: []edge.ListChoice{{Value: "todo", Label: "Todo"}, {Value: "in_progress", Label: "In progress"}},
	}},
	{ID: "Col0CM3T8QARH", Name: "Points", Key: "Col0CM4RECH2R", Type: "number"},
	{ID: "Col0MSG", Name: "Thread", Key: "msg", Type: "message"},
	{ID: "Col0CM1SQSU07", Name: "Release link", Key: "Col0CMBVAHHTP", Type: "link"},
	{ID: "Col0CMC07TESZ", Name: "Contact", Key: "Col0CM1T24TP1", Type: "email"},
	{ID: "Col0CNBKS297A", Name: "Phone", Key: "Col0CMK5J7PA5", Type: "phone"},
	{ID: "Col0CMK5JJ23B", Name: "Channel", Key: "Col0CMB22PEG3", Type: "channel"},
}

func testResolveUser(s string) (string, error) {
	switch s {
	case "U06HLDHLLMQ":
		return s, nil
	case "@jane", "jane":
		return "U0JANE0001", nil
	}
	return "", errors.New("unknown user")
}

func testResolveChannel(s string) (string, error) {
	switch s {
	case "C02AJDP9U", "#general", "general":
		return "C02AJDP9U", nil
	}
	return "", errors.New("unknown channel")
}

var testRefs = refs{
	userID:      testResolveUser,
	channelID:   testResolveChannel,
	userName:    func(string) string { return "@me" },
	channelName: func(string) string { return "#general" },
}

func cellsByColumn(t *testing.T, cells []edge.ListCell) map[string]edge.ListCell {
	m := map[string]edge.ListCell{}
	for _, c := range cells {
		m[c["column_id"].(string)] = c
	}
	return m
}

func TestUnitParseListID(t *testing.T) {
	for in, want := range map[string]string{
		"F0CM4R8HKBP": "F0CM4R8HKBP",
		"https://bandlab.slack.com/lists/T02AJDP9A/F0CM4R8HKBP":             "F0CM4R8HKBP",
		"https://bandlab.slack.com/lists/T02AJDP9A/F0CM4R8HKBP?record_id=x": "F0CM4R8HKBP",
	} {
		got, err := parseListID(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	_, err := parseListID("C0123456789")
	assert.Error(t, err)
}

// The typed keys and shapes below are the ones lists.cells.update accepted live.
func TestUnitBuildCellsTypedValues(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{
		"name":      "Fix login",
		"Completed": true,
		"assignee":  []any{"U06HLDHLLMQ", "@jane"},
		"Due Date":  "2026-12-01",
		"Status":    "in progress",
		"Points":    float64(5),
	}, "Rec0CLUNQ5T39", testRefs)
	require.NoError(t, err)
	m := cellsByColumn(t, cells)

	assert.Equal(t, "Rec0CLUNQ5T39", m["Col00"]["row_id"])
	assert.Equal(t, true, m["Col00"]["checkbox"])
	assert.Equal(t, []string{"U06HLDHLLMQ", "U0JANE0001"}, m["Col01"]["user"])
	assert.Equal(t, []string{"2026-12-01"}, m["Col02"]["date"])
	assert.Equal(t, []string{"in_progress"}, m["Col0CLUNU1GJK"]["select"])
	assert.Equal(t, []float64{5}, m["Col0CM3T8QARH"]["number"])

	rt, err := json.Marshal(m["Col0CN4FCPTBJ"]["rich_text"])
	require.NoError(t, err)
	assert.JSONEq(t, `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Fix login"}]}]}]`, string(rt))
}

func TestUnitBuildCellsNewItemHasNoRowID(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{"Name": "x"}, "", testRefs)
	require.NoError(t, err)
	_, has := cells[0]["row_id"]
	assert.False(t, has)
}

func TestUnitBuildCellsNilClears(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{"Assignee": nil, "Status": nil, "Name": nil}, "Rec0CLUNQ5T39", testRefs)
	require.NoError(t, err)
	m := cellsByColumn(t, cells)
	assert.Equal(t, []string{}, m["Col01"]["user"])
	assert.Equal(t, []string{}, m["Col0CLUNU1GJK"]["select"])
	assert.Equal(t, []any{}, m["Col0CN4FCPTBJ"]["rich_text"])
}

func TestUnitBuildCellsRejectsBadInput(t *testing.T) {
	cases := map[string]map[string]any{
		"unknown column":     {"Nope": "x"},
		"bad option":         {"Status": "Shipped"},
		"bad date format":    {"Due Date": "01/12/2026"},
		"impossible date":    {"Due Date": "2026-02-30"},
		"unknown user":       {"Assignee": "@ghost"},
		"bad checkbox":       {"Completed": "maybe"},
		"unsupported column": {"Thread": "https://x.slack.com/archives/C1/p1"},
	}
	for name, fields := range cases {
		_, err := buildCells(testSchema, fields, "Rec0CLUNQ5T39", testRefs)
		assert.Error(t, err, name)
	}
}

func TestUnitFieldsArgAcceptsObjectOrJSONString(t *testing.T) {
	m, err := fieldsArg(map[string]any{"Name": "a"})
	require.NoError(t, err)
	assert.Equal(t, "a", m["Name"])

	m, err = fieldsArg(`{"Name":"b"}`)
	require.NoError(t, err)
	assert.Equal(t, "b", m["Name"])

	_, err = fieldsArg(`not json`)
	assert.Error(t, err)
}

func TestUnitRecordsCSVRendersEachType(t *testing.T) {
	yes := true
	records := []edge.ListRecord{{ID: "Rec0CLUNQ5T39", Fields: []edge.ListField{
		{ColumnID: "Col0CN4FCPTBJ", Text: "probe one"},
		{ColumnID: "Col00", Checkbox: &yes},
		{ColumnID: "Col01", User: []string{"U06HLDHLLMQ"}},
		{ColumnID: "Col02", Date: []string{"2026-12-01"}},
		{ColumnID: "Col0CLUNU1GJK", Select: []string{"in_progress"}},
		{ColumnID: "Col0CM3T8QARH", Number: []float64{5}},
		{ColumnID: "Col0MSG", Message: []edge.ListMessageRef{{Value: "https://x.slack.com/archives/C1/p1"}}},
	}}}
	out := recordsCSV(testSchema, records, testRefs)
	assert.Equal(t,
		"RowID,Name,Completed,Assignee,Due Date,Status,Points,Thread,Release link,Contact,Phone,Channel\n"+
			"Rec0CLUNQ5T39,probe one,true,@me,2026-12-01,In progress,5,https://x.slack.com/archives/C1/p1,,,,\n", out)
}

func TestUnitListsWritesGatedByEnv(t *testing.T) {
	h := &ListsHandler{}
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"list_id": "F0CM4R8HKBP"}

	t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "")
	_, err := h.writableList(req)
	assert.ErrorContains(t, err, "disabled")

	t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "F0OTHER0001")
	_, err = h.writableList(req)
	assert.ErrorContains(t, err, "not allowed")

	t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "F0OTHER0001,F0CM4R8HKBP")
	id, err := h.writableList(req)
	require.NoError(t, err)
	assert.Equal(t, "F0CM4R8HKBP", id)

	t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "!F0CM4R8HKBP")
	_, err = h.writableList(req)
	assert.ErrorContains(t, err, "not allowed")

	t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "true")
	_, err = h.writableList(req)
	assert.NoError(t, err)

	for _, off := range []string{"false", "0", "OFF"} {
		t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", off)
		_, err = h.writableList(req)
		assert.ErrorContains(t, err, "disabled", off)
		assert.False(t, ListsWritesOn(nil), off)
	}
}

// The --enabled-tools flag never reaches SLACK_MCP_ENABLED_TOOLS, so the handler must use the list it was given.
func TestUnitListsWritesOnFromEnabledToolsList(t *testing.T) {
	t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "")
	t.Setenv("SLACK_MCP_ENABLED_TOOLS", "")
	assert.False(t, ListsWritesOn([]string{"lists_list", "lists_items_read"}))
	assert.True(t, ListsWritesOn([]string{"lists_list", "lists_item_add"}))

	h := &ListsHandler{enabledTools: []string{"lists_item_update"}}
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"list_id": "F0CM4R8HKBP"}
	_, err := h.writableList(req)
	assert.NoError(t, err)
}

func TestUnitListsCreateRefusedUnderAllowlist(t *testing.T) {
	h := &ListsHandler{}
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"name": "x"}

	t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "F0CM4R8HKBP")
	_, err := h.ListsCreateHandler(t.Context(), req)
	assert.ErrorContains(t, err, "named Lists only")

	t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "false")
	_, err = h.ListsCreateHandler(t.Context(), req)
	assert.ErrorContains(t, err, "disabled")
}

func TestUnitParseListIDIgnoresFInTeamID(t *testing.T) {
	got, err := parseListID("https://x.slack.com/lists/T0FABCDE123/F07ZZZZZZZZ")
	require.NoError(t, err)
	assert.Equal(t, "F07ZZZZZZZZ", got)
}

func TestUnitTextColumnKeepsLongNumbersPlain(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{"Name": float64(20261201)}, "", testRefs)
	require.NoError(t, err)
	b, err := json.Marshal(cells[0]["rich_text"])
	require.NoError(t, err)
	assert.Contains(t, string(b), `"text":"20261201"`)
}

func TestUnitNumbersAcceptArraysAndStringsSkipBlanks(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{"Points": []any{float64(3)}, "Assignee": []any{"", "@jane"}}, "Rec0CLUNQ5T39", testRefs)
	require.NoError(t, err)
	m := cellsByColumn(t, cells)
	assert.Equal(t, []float64{3}, m["Col0CM3T8QARH"]["number"])
	assert.Equal(t, []string{"U0JANE0001"}, m["Col01"]["user"])
}

// Link, email, phone and channel cells in the shapes lists.cells.update accepted live (CUF-0080).
func TestUnitBuildCellsLinkEmailPhoneChannel(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{
		"Release link": map[string]any{"url": "https://example.com/release/1", "name": "Release 1"},
		"Contact":      "qa@example.com",
		"Phone":        "+1 555 555 0123",
		"Channel":      "#general",
	}, "Rec0CMM019TJQ", testRefs)
	require.NoError(t, err)
	m := cellsByColumn(t, cells)

	b, err := json.Marshal(m["Col0CM1SQSU07"]["link"])
	require.NoError(t, err)
	assert.JSONEq(t, `[{"original_url":"https://example.com/release/1","display_as_url":false,"display_name":"Release 1"}]`, string(b))
	assert.Equal(t, []string{"qa@example.com"}, m["Col0CMC07TESZ"]["email"])
	assert.Equal(t, []string{"+1 555 555 0123"}, m["Col0CNBKS297A"]["phone"])
	assert.Equal(t, []string{"C02AJDP9U"}, m["Col0CMK5JJ23B"]["channel"])

	cells, err = buildCells(testSchema, map[string]any{"Release link": "https://example.com/r/2"}, "Rec0CMM019TJQ", testRefs)
	require.NoError(t, err)
	b, err = json.Marshal(cells[0]["link"])
	require.NoError(t, err)
	assert.JSONEq(t, `[{"original_url":"https://example.com/r/2","display_as_url":true}]`, string(b))
}

func TestUnitBuildCellsClearsLinkEmailPhoneChannel(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{"Release link": nil, "Contact": nil, "Phone": "", "Channel": nil}, "Rec0CMM019TJQ", testRefs)
	require.NoError(t, err)
	m := cellsByColumn(t, cells)
	assert.Equal(t, []any{}, m["Col0CM1SQSU07"]["link"])
	assert.Equal(t, []string{}, m["Col0CMC07TESZ"]["email"])
	assert.Equal(t, []string{}, m["Col0CNBKS297A"]["phone"])
	assert.Equal(t, []string{}, m["Col0CMK5JJ23B"]["channel"])
}

func TestUnitBuildCellsRejectsBadLinkEmailPhoneChannel(t *testing.T) {
	cases := map[string]map[string]any{
		"link without host":  {"Release link": "release-1"},
		"link object no url": {"Release link": map[string]any{"name": "x"}},
		"bad email":          {"Contact": "qa at example"},
		"two emails":         {"Contact": []any{"a@example.com", "b@example.com"}},
		"bad phone":          {"Phone": "call me"},
		"unknown channel":    {"Channel": "#nowhere"},
	}
	for name, fields := range cases {
		_, err := buildCells(testSchema, fields, "Rec0CMM019TJQ", testRefs)
		assert.Error(t, err, name)
	}
}

func TestUnitRecordsCSVRendersLinkEmailPhoneChannel(t *testing.T) {
	records := []edge.ListRecord{{ID: "Rec0CMM019TJQ", Fields: []edge.ListField{
		{ColumnID: "Col0CM1SQSU07", Link: []edge.ListLink{{OriginalURL: "https://example.com/release/1", DisplayName: "Release 1"}}},
		{ColumnID: "Col0CMC07TESZ", Email: []string{"qa@example.com"}},
		{ColumnID: "Col0CNBKS297A", Phone: []string{"+15555550123"}},
		{ColumnID: "Col0CMK5JJ23B", Channel: []string{"C02AJDP9U"}},
	}}}
	schema := testSchema[len(testSchema)-4:]
	assert.Equal(t,
		"RowID,Release link,Contact,Phone,Channel\n"+
			"Rec0CMM019TJQ,Release 1 <https://example.com/release/1>,qa@example.com,+15555550123,#general\n",
		recordsCSV(schema, records, testRefs))
}

func TestUnitColumnTypeAliases(t *testing.T) {
	for in, want := range map[string]struct {
		typ   string
		multi bool
	}{
		"text": {"text", false}, "Person": {"user", false}, "people": {"user", true}, "URL": {"link", false},
		"multi-select": {"select", true}, "multi_select": {"select", true}, "select": {"select", false}, "rating": {"rating", false},
	} {
		typ, multi, err := columnType(in)
		require.NoError(t, err, in)
		assert.Equal(t, want.typ, typ, in)
		assert.Equal(t, want.multi, multi, in)
	}
	_, _, err := columnType(" ")
	assert.Error(t, err)
}

var optValueRe = regexp.MustCompile(`^Opt[A-Z0-9]{8}$`)

func choicesOf(t *testing.T, opts map[string]any) []map[string]any {
	raw, ok := opts["choices"].([]map[string]any)
	require.True(t, ok, "choices is %T", opts["choices"])
	return raw
}

func TestUnitColumnOptionsNewSelect(t *testing.T) {
	opts, err := columnOptions("select", nil, []string{"Ready", " passed ", "", "READY"}, nil)
	require.NoError(t, err)
	ch := choicesOf(t, opts)
	require.Len(t, ch, 2)
	assert.Equal(t, "Ready", ch[0]["label"])
	assert.Equal(t, "passed", ch[1]["label"])
	for _, c := range ch {
		assert.Regexp(t, optValueRe, c["value"])
		assert.NotEmpty(t, c["color"])
	}
	assert.NotEqual(t, ch[0]["value"], ch[1]["value"])
	assert.NotEqual(t, ch[0]["color"], ch[1]["color"])
	_, has := opts["format"]
	assert.False(t, has)

	yes := true
	opts, err = columnOptions("select", nil, []string{"iOS", "Android"}, &yes)
	require.NoError(t, err)
	assert.Equal(t, "multi_select", opts["format"])

	opts, err = columnOptions("link", nil, nil, nil)
	require.NoError(t, err)
	assert.Nil(t, opts)
}

func templateStatus() *edge.ListColumnOptions {
	return &edge.ListColumnOptions{
		Choices: []edge.ListChoice{{Value: "Opt7MNHB19N", Label: "Not started", Color: "gray"}, {Value: "OptTR35W8NA", Label: "Done", Color: "green"}},
		Format:  "single_select",
		Raw: map[string]any{
			"choices": []any{
				map[string]any{"value": "Opt7MNHB19N", "label": "Not started", "color": "gray"},
				map[string]any{"value": "OptTR35W8NA", "label": "Done", "color": "green"},
			},
			"format":              "single_select",
			"default_value":       "Opt7MNHB19N",
			"default_value_typed": map[string]any{"select": []any{"Opt7MNHB19N"}},
		},
	}
}

// Slack replaces options whole: a kept label must keep its value or every cell holding it goes blank.
func TestUnitColumnOptionsKeepsExistingChoices(t *testing.T) {
	opts, err := columnOptions("select", templateStatus(), []string{"not started", "Shipped", "Done"}, nil)
	require.NoError(t, err)
	ch := choicesOf(t, opts)
	require.Len(t, ch, 3)
	assert.Equal(t, map[string]any{"value": "Opt7MNHB19N", "label": "not started", "color": "gray"}, ch[0])
	assert.Regexp(t, optValueRe, ch[1]["value"])
	assert.NotContains(t, []any{"gray", "green"}, ch[1]["color"])
	assert.Equal(t, "OptTR35W8NA", ch[2]["value"])
	assert.Equal(t, "single_select", opts["format"])
	assert.Equal(t, "Opt7MNHB19N", opts["default_value"])
}

func TestUnitColumnOptionsDropsDefaultOfRemovedChoice(t *testing.T) {
	opts, err := columnOptions("select", templateStatus(), []string{"Done"}, nil)
	require.NoError(t, err)
	_, has := opts["default_value"]
	assert.False(t, has)
	_, has = opts["default_value_typed"]
	assert.False(t, has)
}

func TestUnitColumnOptionsMultipleForPeopleAndChannels(t *testing.T) {
	yes, no := true, false
	existing := &edge.ListColumnOptions{Format: "single_entity", Raw: map[string]any{"format": "single_entity", "show_member_name": true}}
	opts, err := columnOptions("user", existing, nil, &yes)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"format": "multi_entity", "show_member_name": true}, opts)

	opts, err = columnOptions("channel", nil, nil, &no)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"format": "single_entity"}, opts)

	status := templateStatus()
	opts, err = columnOptions("select", status, nil, &yes)
	require.NoError(t, err)
	assert.Equal(t, "multi_select", opts["format"])
	assert.Equal(t, status.Raw["choices"], opts["choices"])
	assert.Equal(t, "single_select", status.Raw["format"], "the column read from Slack is left untouched")
}

func TestUnitColumnOptionsRejectsMisplacedArgs(t *testing.T) {
	yes := true
	_, err := columnOptions("text", nil, []string{"a"}, nil)
	assert.ErrorContains(t, err, "select")
	_, err = columnOptions("number", nil, nil, &yes)
	assert.ErrorContains(t, err, "multiple")
}

func TestUnitColumnNameMustBeFree(t *testing.T) {
	assert.ErrorContains(t, columnNameFree(testSchema, "status", ""), "already")
	assert.NoError(t, columnNameFree(testSchema, "Status", "Col0CLUNU1GJK"))
	assert.NoError(t, columnNameFree(testSchema, "Tester", ""))
	assert.Error(t, columnNameFree(testSchema, "  ", ""))
}

func TestUnitPrimaryColumnCannotBeDeleted(t *testing.T) {
	_, err := columnToDelete(testSchema, "Name")
	assert.ErrorContains(t, err, "primary")
	col, err := columnToDelete(testSchema, "points")
	require.NoError(t, err)
	assert.Equal(t, "Col0CM4RECH2R", col.Key)
}

func TestUnitColumnToolsGatedLikeItemWrites(t *testing.T) {
	h := &ListsHandler{}
	req := mcp.CallToolRequest{}
	req.Params.Arguments = map[string]any{"list_id": "F0CM4R8HKBP", "name": "Tester", "type": "user", "column": "Status"}
	handlers := map[string]func(context.Context, mcp.CallToolRequest) (*mcp.CallToolResult, error){
		"add": h.ListsColumnAddHandler, "update": h.ListsColumnUpdateHandler, "delete": h.ListsColumnDeleteHandler,
	}
	for name, fn := range handlers {
		t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "false")
		_, err := fn(t.Context(), req)
		assert.ErrorContains(t, err, "disabled", name)

		t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "F0OTHER0001")
		_, err = fn(t.Context(), req)
		assert.ErrorContains(t, err, "not allowed", name)
	}

	t.Setenv("SLACK_MCP_LISTS_WRITE_TOOL", "")
	for _, tool := range []string{"lists_column_add", "lists_column_update", "lists_column_delete"} {
		assert.True(t, ListsWritesOn([]string{tool}), tool)
	}
}

func TestUnitSchemaCSVShowsWhichColumnsTakeSeveralValues(t *testing.T) {
	schema := []edge.ListColumn{
		{Name: "Platform", Type: "select", Options: &edge.ListColumnOptions{Format: "multi_select", Choices: []edge.ListChoice{{Label: "iOS"}, {Label: "Android"}}}},
		{Name: "Tester", Type: "user", Options: &edge.ListColumnOptions{Format: "multi_entity"}},
		{Name: "Owner", Type: "user", Options: &edge.ListColumnOptions{Format: "single_entity"}},
		{Name: "Notes", Type: "text"},
	}
	assert.Equal(t, "Column,Type,Options,Multiple,Wrap\nPlatform,select,iOS|Android,true,false\nTester,user,,true,false\nOwner,user,,false,false\nNotes,text,,,false\n", schemaCSV(schema, nil))
}

func TestUnitBuildCellsSeveralLinksInOneCell(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{"Release link": []any{
		"https://x.io/AIR-1",
		map[string]any{"url": "https://x.io/AIR-2", "name": "AIR-2"},
		"[AIR-3](https://x.io/AIR-3)",
	}}, "Rec0CMM019TJQ", testRefs)
	require.NoError(t, err)
	b, err := json.Marshal(cells[0]["link"])
	require.NoError(t, err)
	assert.JSONEq(t, `[{"original_url":"https://x.io/AIR-1","display_as_url":true},
		{"original_url":"https://x.io/AIR-2","display_as_url":false,"display_name":"AIR-2"},
		{"original_url":"https://x.io/AIR-3","display_as_url":false,"display_name":"AIR-3"}]`, string(b))

	_, err = buildCells(testSchema, map[string]any{"Release link": []any{"https://x.io/1", "nope"}}, "Rec0CMM019TJQ", testRefs)
	assert.ErrorContains(t, err, "not a full URL")
}
