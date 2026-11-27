package handler

import (
	"testing"

	"github.com/korotovsky/slack-mcp-server/pkg/provider/edge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func boolp(b bool) *bool { return &b }
func intp(n int) *int    { return &n }

var viewSchema = []edge.ListColumn{
	{ID: "Col1", Key: "name", Name: "Version", Type: "text", IsPrimary: true},
	{ID: "Col2", Key: "k2", Name: "Stage", Type: "select"},
	{ID: "Col3", Key: "k3", Name: "Change", Type: "text"},
	{ID: "Col4", Key: "k4", Name: "Release notes", Type: "link"},
	{ID: "Col5", Key: "k5", Name: "Beta date", Type: "date"},
}

func viewInfo() edge.ListFile {
	var f edge.ListFile
	f.ListMetadata.Schema = viewSchema
	f.ListMetadata.Views = []edge.ListView{
		{ID: "ViewRec", Name: "Record", Type: "record", Columns: []edge.ListViewColumn{
			{ID: "Col1", Key: "name", Position: "5000000000"}, {ID: "Col4", Key: "k4", Position: "5000000001"},
		}},
		{ID: "ViewAll", Name: "All items", Type: "table", IsAllItemsView: true, Columns: []edge.ListViewColumn{
			{ID: "Col1", Key: "name", Position: "5000000000", Visible: true},
			{ID: "Col3", Key: "k3", Position: "5000000002", Visible: true, ShouldWrapText: boolp(true)},
			{ID: "Col2", Key: "k2", Position: "5000000001.V", Visible: true},
			{ID: "Col4", Key: "k4", Position: "5000000001", Visible: true},
		}},
	}
	return f
}

func names(cols []edge.ListColumn) []string {
	out := make([]string, len(cols))
	for i, c := range cols {
		out[i] = c.Name
	}
	return out
}

// The web grid follows the All items view's positions, not schema order; unplaced columns go last.
func TestUnitSchemaFollowsGridViewOrder(t *testing.T) {
	info := viewInfo()
	assert.Equal(t, []string{"Version", "Release notes", "Stage", "Change", "Beta date"}, names(gridSchema(info)))
	assert.Equal(t, "ViewAll", gridView(info).ID)
}

func TestUnitSchemaCSVShowsWrap(t *testing.T) {
	info := viewInfo()
	out := schemaCSV(gridSchema(info), gridView(info))
	assert.Equal(t, "Column,Type,Options,Multiple,Wrap\nVersion,text,,,false\nRelease notes,link,,,false\nStage,select,,,false\nChange,text,,,true\nBeta date,date,,,false\n", out)
}

func TestUnitViewChangeMovesByGridPosition(t *testing.T) {
	info := viewInfo()
	changes, err := viewColumnChanges(info, viewSchema[1], intp(2), nil) // Stage to second place
	require.NoError(t, err)
	assert.Equal(t, []map[string]any{{"key": "k2", "position": 1}}, changes)

	changes, err = viewColumnChanges(info, viewSchema[1], intp(3), nil) // already third: nothing to send
	require.NoError(t, err)
	assert.Empty(t, changes)
}

func TestUnitViewChangeSetsWrap(t *testing.T) {
	changes, err := viewColumnChanges(viewInfo(), viewSchema[3], nil, boolp(true))
	require.NoError(t, err)
	assert.Equal(t, []map[string]any{{"key": "k4", "should_wrap_text": true}}, changes)
}

func TestUnitViewChangeRefusesPrimaryAndOutOfRange(t *testing.T) {
	info := viewInfo()
	_, err := viewColumnChanges(info, viewSchema[0], intp(2), nil)
	assert.ErrorContains(t, err, "primary")
	_, err = viewColumnChanges(info, viewSchema[2], intp(1), nil)
	assert.ErrorContains(t, err, "first place")
	_, err = viewColumnChanges(info, viewSchema[2], intp(6), nil)
	assert.ErrorContains(t, err, "between 2 and 4")
	_, err = viewColumnChanges(info, viewSchema[4], intp(2), nil)
	assert.ErrorContains(t, err, "not in the List's grid")
}
