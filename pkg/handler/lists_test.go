package handler

import (
	"encoding/json"
	"errors"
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
	}, "Rec0CLUNQ5T39", testResolveUser)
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
	cells, err := buildCells(testSchema, map[string]any{"Name": "x"}, "", testResolveUser)
	require.NoError(t, err)
	_, has := cells[0]["row_id"]
	assert.False(t, has)
}

func TestUnitBuildCellsNilClears(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{"Assignee": nil, "Status": nil, "Name": nil}, "Rec0CLUNQ5T39", testResolveUser)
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
		_, err := buildCells(testSchema, fields, "Rec0CLUNQ5T39", testResolveUser)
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
	out := recordsCSV(testSchema, records, func(id string) string { return "@me" })
	assert.Equal(t,
		"RowID,Name,Completed,Assignee,Due Date,Status,Points,Thread\n"+
			"Rec0CLUNQ5T39,probe one,true,@me,2026-12-01,In progress,5,https://x.slack.com/archives/C1/p1\n", out)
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
	cells, err := buildCells(testSchema, map[string]any{"Name": float64(20261201)}, "", testResolveUser)
	require.NoError(t, err)
	b, err := json.Marshal(cells[0]["rich_text"])
	require.NoError(t, err)
	assert.Contains(t, string(b), `"text":"20261201"`)
}

func TestUnitNumbersAcceptArraysAndStringsSkipBlanks(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{"Points": []any{float64(3)}, "Assignee": []any{"", "@jane"}}, "Rec0CLUNQ5T39", testResolveUser)
	require.NoError(t, err)
	m := cellsByColumn(t, cells)
	assert.Equal(t, []float64{3}, m["Col0CM3T8QARH"]["number"])
	assert.Equal(t, []string{"U0JANE0001"}, m["Col01"]["user"])
}
