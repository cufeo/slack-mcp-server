package edge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Pins the wire format the live lists.* API accepted on xoxc tokens (CUF-0073 probes).
func listsTestClient(t *testing.T, reply string, got *url.Values, path *string) *Client {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		*got = r.PostForm
		*path = r.URL.Path
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	return &Client{cl: srv.Client(), webclientAPI: srv.URL + "/api/", token: "xoxc-test"}
}

func TestUnitListsCellsUpdateWireFormat(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":true}`, &form, &path)

	err := cl.ListsCellsUpdate(context.Background(), "F0CM4R8HKBP", []ListCell{
		{"row_id": "Rec0CLUNQ5T39", "column_id": "Col00", "checkbox": true},
		{"row_id": "Rec0CLUNQ5T39", "column_id": "Col01", "user": []string{"U06HLDHLLMQ"}},
	})
	require.NoError(t, err)

	assert.Equal(t, "/api/lists.cells.update", path)
	assert.Equal(t, "xoxc-test", form.Get("token"))
	assert.Equal(t, "F0CM4R8HKBP", form.Get("list_id"))
	var cells []map[string]any
	require.NoError(t, json.Unmarshal([]byte(form.Get("cells")), &cells))
	assert.Equal(t, true, cells[0]["checkbox"])
	assert.Equal(t, []any{"U06HLDHLLMQ"}, cells[1]["user"])
}

func TestUnitListsRecordsDeleteSendsIDsAsJSON(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":true}`, &form, &path)

	require.NoError(t, cl.ListsRecordsDelete(context.Background(), "F1", []string{"Rec0AAAAAAAA", "Rec0BBBBBBBB"}))
	assert.Equal(t, "/api/lists.records.deleteMultiple", path)
	assert.JSONEq(t, `["Rec0AAAAAAAA","Rec0BBBBBBBB"]`, form.Get("ids"))
}

func TestUnitListsAPIErrorCarriesSlackMessages(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":false,"error":"invalid_arguments","response_metadata":{"messages":["[ERROR] missing required field: cells"]}}`, &form, &path)

	err := cl.ListsCellsUpdate(context.Background(), "F1", nil)
	require.Error(t, err)
	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, "invalid_arguments", apiErr.Err)
	assert.Contains(t, apiErr.Metadata.Messages, "[ERROR] missing required field: cells")
}

func TestUnitListsRecordsListParsesTypedFields(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":true,"records":[{"id":"Rec0CLUNQ5T39","list_id":"F0CM4R8HKBP","fields":[
		{"key":"todo_completed","value":true,"checkbox":true,"column_id":"Col00"},
		{"key":"todo_due_date","value":"2026-12-01","date":["2026-12-01"],"timestamp":[-1],"column_id":"Col02"},
		{"key":"name","value":"[]","text":"probe one","rich_text":[],"column_id":"Col0CN4FCPTBJ"}]}],
		"response_metadata":{"next_cursor":"abc"}}`, &form, &path)

	resp, err := cl.ListsRecordsList(context.Background(), "F0CM4R8HKBP", 10, "")
	require.NoError(t, err)
	assert.Equal(t, "10", form.Get("limit"))
	assert.Equal(t, "abc", resp.ResponseMetadata.NextCursor)
	f := resp.Records[0].Fields
	require.NotNil(t, f[0].Checkbox)
	assert.True(t, *f[0].Checkbox)
	assert.Equal(t, []string{"2026-12-01"}, f[1].Date)
	assert.Equal(t, "probe one", f[2].Text)
}
