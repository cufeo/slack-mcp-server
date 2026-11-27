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

// Shapes below are the ones lists.columns.* accepted live (CUF-0080 probes); the reply carries the whole List.
func TestUnitListsColumnsCreateWireFormat(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":true,"list":{"id":"F1","list_metadata":{"schema":[
		{"id":"Col0CMBV96ZUM","name":"Tester","key":"Col0CMH2YSCTU","type":"user","options":{"format":"multi_entity","show_member_name":true}}]}}}`, &form, &path)

	f, err := cl.ListsColumnsCreate(context.Background(), "F1", "Tester", "user", map[string]any{"format": "multi_entity"})
	require.NoError(t, err)
	assert.Equal(t, "/api/lists.columns.create", path)
	assert.Equal(t, "F1", form.Get("list_id"))
	assert.Equal(t, "Tester", form.Get("name"))
	assert.Equal(t, "user", form.Get("type"))
	assert.JSONEq(t, `{"format":"multi_entity"}`, form.Get("options"))
	require.Len(t, f.ListMetadata.Schema, 1)
	assert.Equal(t, "Col0CMH2YSCTU", f.ListMetadata.Schema[0].Key)
}

func TestUnitListsColumnsCreateOmitsNilOptions(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":true,"list":{"id":"F1"}}`, &form, &path)

	_, err := cl.ListsColumnsCreate(context.Background(), "F1", "Release link", "link", nil)
	require.NoError(t, err)
	_, has := form["options"]
	assert.False(t, has)
}

func TestUnitListsColumnsUpdateSendsOnlyWhatChanges(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":true,"list":{"id":"F1"}}`, &form, &path)

	_, err := cl.ListsColumnsUpdate(context.Background(), "F1", "Col0CMB1N9F2P", "QA status", "", nil)
	require.NoError(t, err)
	assert.Equal(t, "/api/lists.columns.update", path)
	assert.Equal(t, "Col0CMB1N9F2P", form.Get("key"))
	assert.Equal(t, "QA status", form.Get("name"))
	for _, k := range []string{"type", "options"} {
		_, has := form[k]
		assert.False(t, has, k)
	}

	_, err = cl.ListsColumnsUpdate(context.Background(), "F1", "Col0CMB1N9F2P", "", "select", map[string]any{"choices": []any{}})
	require.NoError(t, err)
	assert.Equal(t, "select", form.Get("type"))
	assert.JSONEq(t, `{"choices":[]}`, form.Get("options"))
	_, has := form["name"]
	assert.False(t, has)
}

func TestUnitListsColumnsDeleteByKey(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":true}`, &form, &path)

	require.NoError(t, cl.ListsColumnsDelete(context.Background(), "F1", "Col0CNBKW377A"))
	assert.Equal(t, "/api/lists.columns.delete", path)
	assert.Equal(t, "Col0CNBKW377A", form.Get("key"))
}

// lists.columns.update replaces options whole, so every key Slack sent has to survive a read.
func TestUnitListColumnOptionsKeepEveryKey(t *testing.T) {
	var c ListColumn
	require.NoError(t, json.Unmarshal([]byte(`{"id":"Col1","type":"select","options":{
		"choices":[{"value":"Opt7MNHB19N","label":"Not started","color":"gray"}],
		"format":"single_select","default_value":"Opt7MNHB19N","default_value_typed":{"select":["Opt7MNHB19N"]}}}`), &c))
	require.NotNil(t, c.Options)
	assert.Equal(t, "single_select", c.Options.Format)
	assert.Equal(t, "gray", c.Options.Choices[0].Color)
	assert.Equal(t, "Opt7MNHB19N", c.Options.Raw["default_value"])
	assert.Contains(t, c.Options.Raw, "default_value_typed")
}

func TestUnitListsRecordsListParsesLinkEmailPhoneChannel(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":true,"records":[{"id":"Rec0CMM019TJQ","fields":[
		{"key":"Col0CMBVAHHTP","value":"{}","link":[{"originalUrl":"https://example.com/release/1","attachment":{},"displayAsUrl":false,"displayName":"Release 1"}],"column_id":"Col0CM1SQSU07"},
		{"key":"Col0CM1T24TP1","value":"qa@example.com","email":["qa@example.com"],"column_id":"Col0CMC07TESZ"},
		{"key":"Col0CMK5J7PA5","value":"+15555550123","phone":["+15555550123"],"column_id":"Col0CNBKS297A"},
		{"key":"Col0CMB22PEG3","value":"C02AJDP9U","channel":["C02AJDP9U"],"column_id":"Col0CMK5JJ23B"}]}]}`, &form, &path)

	resp, err := cl.ListsRecordsList(context.Background(), "F1", 10, "")
	require.NoError(t, err)
	f := resp.Records[0].Fields
	assert.Equal(t, []ListLink{{OriginalURL: "https://example.com/release/1", DisplayName: "Release 1"}}, f[0].Link)
	assert.Equal(t, []string{"qa@example.com"}, f[1].Email)
	assert.Equal(t, []string{"+15555550123"}, f[2].Phone)
	assert.Equal(t, []string{"C02AJDP9U"}, f[3].Channel)
}

func TestUnitListsViewsUpdateColumnWireFormat(t *testing.T) {
	var form url.Values
	var path string
	cl := listsTestClient(t, `{"ok":true,"list":{"id":"F1"}}`, &form, &path)

	_, err := cl.ListsViewsUpdateColumn(context.Background(), "F1", "View0CMMU964NQ", map[string]any{"key": "Col0CMGBUCTE2", "position": 5})
	require.NoError(t, err)
	assert.Equal(t, "/api/lists.views.update", path)
	assert.Equal(t, "F1", form.Get("list_id"))
	assert.Equal(t, "View0CMMU964NQ", form.Get("id"))
	// The system "All items" view refuses id, visible and the columns array; a number position is an index.
	assert.JSONEq(t, `{"key":"Col0CMGBUCTE2","position":5}`, form.Get("column"))
	_, has := form["columns"]
	assert.False(t, has)
}

func TestUnitListFileParsesViews(t *testing.T) {
	var f ListFile
	require.NoError(t, json.Unmarshal([]byte(`{"id":"F1","list_metadata":{"schema":[],"views":[
		{"id":"View0CMC0UK8GK","name":"Record","type":"record","columns":[{"visible":true,"key":"name","id":"Col1","position":"5000000000"}]},
		{"id":"View0CMMU964NQ","name":"All items","type":"table","is_all_items_view":true,"columns":[
			{"visible":true,"key":"name","id":"Col1","position":"5000000000","width":200},
			{"visible":true,"key":"Col0CMJ5C7BDY","id":"Col2","position":"5000000001.V","should_wrap_text":true}]}]}}`), &f))
	require.Len(t, f.ListMetadata.Views, 2)
	v := f.ListMetadata.Views[1]
	assert.True(t, v.IsAllItemsView)
	assert.Equal(t, "5000000001.V", v.Columns[1].Position)
	require.NotNil(t, v.Columns[1].ShouldWrapText)
	assert.True(t, *v.Columns[1].ShouldWrapText)
	assert.Nil(t, v.Columns[0].ShouldWrapText)
}
