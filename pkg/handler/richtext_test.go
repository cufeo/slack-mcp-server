package handler

import (
	"encoding/json"
	"testing"

	"github.com/korotovsky/slack-mcp-server/pkg/provider/edge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const jiraURL = "https://airbit.atlassian.net/browse/AIR-5944"

func richJSON(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(markdownToRichText(s))
	require.NoError(t, err)
	return string(b)
}

// Text without markdown must reach Slack exactly as the plain writer sent it.
func TestUnitRichTextPlainTextUnchanged(t *testing.T) {
	for _, s := range []string{"1.11.3", "Fix login", "two\nlines", "20261201", "snake_case_name and 2*3*4", "[WIP] draft (v2)", "C:\\path\\file", "a - b", "-5 degrees", "price: $5.00"} {
		want, err := json.Marshal(plainRichText(s))
		require.NoError(t, err)
		assert.Equal(t, string(want), richJSON(t, s), s)
	}
	assert.Equal(t, []any{}, markdownToRichText(""))
}

func TestUnitRichTextBulletWithTicketLink(t *testing.T) {
	got := richJSON(t, "• Find Similar opens with Match BPM off [AIR-5944]("+jiraURL+")")
	assert.JSONEq(t, `[{"type":"rich_text","elements":[{"type":"rich_text_list","style":"bullet","indent":0,"elements":[
		{"type":"rich_text_section","elements":[
			{"type":"text","text":"Find Similar opens with Match BPM off "},
			{"type":"link","url":"`+jiraURL+`","text":"AIR-5944"}]}]}]}]`, got)
}

func TestUnitRichTextConsecutiveBulletsShareOneList(t *testing.T) {
	got := richJSON(t, "Changes\n• one [A-1](https://x.io/1)\n- two\n* three\nThanks")
	assert.JSONEq(t, `[{"type":"rich_text","elements":[
		{"type":"rich_text_section","elements":[{"type":"text","text":"Changes\n"}]},
		{"type":"rich_text_list","style":"bullet","indent":0,"elements":[
			{"type":"rich_text_section","elements":[{"type":"text","text":"one "},{"type":"link","url":"https://x.io/1","text":"A-1"}]},
			{"type":"rich_text_section","elements":[{"type":"text","text":"two"}]},
			{"type":"rich_text_section","elements":[{"type":"text","text":"three"}]}]},
		{"type":"rich_text_section","elements":[{"type":"text","text":"Thanks"}]}]}]`, got)
}

func TestUnitRichTextBareURLAndMentions(t *testing.T) {
	got := richJSON(t, "see https://x.io/a?b=1, ask <@U0JANE0001> in <#C02AJDP9U>")
	assert.JSONEq(t, `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
		{"type":"text","text":"see "},
		{"type":"link","url":"https://x.io/a?b=1"},
		{"type":"text","text":", ask "},
		{"type":"user","user_id":"U0JANE0001"},
		{"type":"text","text":" in "},
		{"type":"channel","channel_id":"C02AJDP9U"}]}]}]`, got)
}

func TestUnitRichTextInlineStyles(t *testing.T) {
	got := richJSON(t, "**bold** _it_ `code` ~~gone~~")
	assert.JSONEq(t, `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
		{"type":"text","text":"bold","style":{"bold":true}},{"type":"text","text":" "},
		{"type":"text","text":"it","style":{"italic":true}},{"type":"text","text":" "},
		{"type":"text","text":"code","style":{"code":true}},{"type":"text","text":" "},
		{"type":"text","text":"gone","style":{"strike":true}}]}]}]`, got)
}

func TestUnitRichTextOrderedAndNestedLists(t *testing.T) {
	got := richJSON(t, "1. first\n2. second\n  • inner")
	assert.JSONEq(t, `[{"type":"rich_text","elements":[
		{"type":"rich_text_list","style":"ordered","indent":0,"elements":[
			{"type":"rich_text_section","elements":[{"type":"text","text":"first"}]},
			{"type":"rich_text_section","elements":[{"type":"text","text":"second"}]}]},
		{"type":"rich_text_list","style":"bullet","indent":1,"elements":[
			{"type":"rich_text_section","elements":[{"type":"text","text":"inner"}]}]}]}]`, got)
}

// What a write sends, a read gives back: the owner's Change cells round-trip.
func TestUnitRichTextRoundTrips(t *testing.T) {
	for _, s := range []string{
		"• Find Similar opens with Match BPM off [AIR-5944](" + jiraURL + ")",
		"• one [AIR-1](https://x.io/1)\n• two (no ticket)\n• three [AIR-3](https://x.io/3)",
		"Intro line\n• a\n• b\nOutro",
		"1. first\n2. second\n  • inner",
		"see https://x.io/a and <@U0JANE0001> in <#C02AJDP9U>",
		"**bold** _it_ `code` ~~gone~~",
		"\\[not a link\\](https://x.io) and \\*\\*not bold\\*\\*",
		"plain 1.11.3",
		"snake_case_name and 2*3*4",
		"[WIP] draft (v2)",
		"C:\\path\\file",
		"two\nlines",
	} {
		blocks := roundTripBlocks(t, markdownToRichText(s))
		assert.Equal(t, s, richTextToMarkdown(blocks), s)
	}
}

func roundTripBlocks(t *testing.T, v []any) []edge.RichTextBlock {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var blocks []edge.RichTextBlock
	require.NoError(t, json.Unmarshal(b, &blocks))
	return blocks
}

// A cell someone typed in Slack: plain text with a bullet and a URL reads as itself.
func TestUnitRichTextReadsSlackTypedCell(t *testing.T) {
	var blocks []edge.RichTextBlock
	require.NoError(t, json.Unmarshal([]byte(`[{"type":"rich_text","block_id":"Qe/Lg","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"• Stay signed in AIR-5952 https://airbit.atlassian.net/browse/AIR-5952"}]}]}]`), &blocks))
	assert.Equal(t, "• Stay signed in AIR-5952 https://airbit.atlassian.net/browse/AIR-5952", richTextToMarkdown(blocks))
}

func TestUnitRecordsCSVRendersTextCellsAsMarkdown(t *testing.T) {
	var f edge.ListField
	require.NoError(t, json.Unmarshal([]byte(`{"column_id":"Col0CN4FCPTBJ","text":"Find Similar AIR-5944","rich_text":[{"type":"rich_text","elements":[{"type":"rich_text_list","style":"bullet","indent":0,"elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"Find Similar "},{"type":"link","url":"`+jiraURL+`","text":"AIR-5944"}]}]}]}]}`), &f))
	out := recordsCSV(testSchema[:1], []edge.ListRecord{{ID: "Rec1", Fields: []edge.ListField{f}}}, testRefs)
	assert.Equal(t, "RowID,Name\nRec1,• Find Similar [AIR-5944]("+jiraURL+")\n", out)
}

func TestUnitBuildCellsTextTakesMarkdown(t *testing.T) {
	cells, err := buildCells(testSchema, map[string]any{"Name": "• Fix [AIR-1](https://x.io/1)"}, "Rec1", testRefs)
	require.NoError(t, err)
	b, err := json.Marshal(cells[0]["rich_text"])
	require.NoError(t, err)
	assert.Contains(t, string(b), `"type":"rich_text_list"`)
	assert.Contains(t, string(b), `{"text":"AIR-1","type":"link","url":"https://x.io/1"}`)
}
