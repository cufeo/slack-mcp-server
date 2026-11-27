package edge

import (
	"context"
	"encoding/json"
	"net/url"
	"runtime/trace"
	"strconv"
	"strings"
)

// lists.* API — the internal Slack Lists API the web client uses.
// The public slackLists.* methods refuse browser session tokens with
// not_allowed_token_type; these accept xoxc/xoxd.

type ListChoice struct {
	Value string `json:"value"`
	Label string `json:"label"`
	Color string `json:"color,omitempty"`
}

type ListColumnOptions struct {
	Choices []ListChoice `json:"choices,omitempty"`
	Format  string       `json:"format,omitempty"`
	// Raw is every option as Slack sent it: lists.columns.update replaces options whole.
	Raw map[string]any `json:"-"`
}

func (o *ListColumnOptions) UnmarshalJSON(b []byte) error {
	type plain ListColumnOptions
	if err := json.Unmarshal(b, (*plain)(o)); err != nil {
		return err
	}
	return json.Unmarshal(b, &o.Raw)
}

type ListColumn struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Key       string             `json:"key"`
	Type      string             `json:"type"`
	IsPrimary bool               `json:"is_primary_column"`
	Options   *ListColumnOptions `json:"options,omitempty"`
}

// ListViewColumn places one column in a view; Position strings sort in display order.
type ListViewColumn struct {
	ID             string   `json:"id"`
	Key            string   `json:"key"`
	Position       string   `json:"position"`
	Visible        bool     `json:"visible"`
	Width          *float64 `json:"width,omitempty"`
	ShouldWrapText *bool    `json:"should_wrap_text,omitempty"`
}

type ListView struct {
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Type           string           `json:"type"`
	IsAllItemsView bool             `json:"is_all_items_view"`
	Columns        []ListViewColumn `json:"columns"`
}

type ListFile struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	User         string `json:"user"`
	Created      int64  `json:"created"`
	Permalink    string `json:"permalink"`
	ListMetadata struct {
		Schema []ListColumn `json:"schema"`
		Views  []ListView   `json:"views"`
	} `json:"list_metadata"`
	ListLimits struct {
		RowCount int `json:"row_count"`
	} `json:"list_limits"`
}

type ListMessageRef struct {
	Value string `json:"value"`
}

type ListLink struct {
	OriginalURL string `json:"originalUrl"`
	DisplayName string `json:"displayName,omitempty"`
}

// RichTextBlock is one Block Kit rich_text block as a text cell stores it.
type RichTextBlock struct {
	Type     string            `json:"type"`
	Elements []RichTextElement `json:"elements"`
}

// RichTextElement covers sections, lists, quotes, preformatted blocks and their inline elements.
type RichTextElement struct {
	Type        string            `json:"type"`
	Text        string            `json:"text,omitempty"`
	URL         string            `json:"url,omitempty"`
	UserID      string            `json:"user_id,omitempty"`
	ChannelID   string            `json:"channel_id,omitempty"`
	UsergroupID string            `json:"usergroup_id,omitempty"`
	Name        string            `json:"name,omitempty"`
	Range       string            `json:"range,omitempty"`
	Fallback    string            `json:"fallback,omitempty"`
	Style       json.RawMessage   `json:"style,omitempty"`
	Indent      int               `json:"indent,omitempty"`
	Offset      int               `json:"offset,omitempty"`
	Elements    []RichTextElement `json:"elements,omitempty"`
}

type ListField struct {
	ColumnID string           `json:"column_id"`
	Key      string           `json:"key"`
	Text     string           `json:"text,omitempty"`
	RichText []RichTextBlock  `json:"rich_text,omitempty"`
	Value    json.RawMessage  `json:"value,omitempty"`
	Checkbox *bool            `json:"checkbox,omitempty"`
	User     []string         `json:"user,omitempty"`
	Date     []string         `json:"date,omitempty"`
	Select   []string         `json:"select,omitempty"`
	Number   []float64        `json:"number,omitempty"`
	Rating   []float64        `json:"rating,omitempty"`
	Message  []ListMessageRef `json:"message,omitempty"`
	Link     []ListLink       `json:"link,omitempty"`
	Email    []string         `json:"email,omitempty"`
	Phone    []string         `json:"phone,omitempty"`
	Channel  []string         `json:"channel,omitempty"`
}

type ListRecord struct {
	ID          string      `json:"id"`
	ListID      string      `json:"list_id"`
	DateCreated int64       `json:"date_created"`
	CreatedBy   string      `json:"created_by"`
	Fields      []ListField `json:"fields"`
}

// ListCell is one cell write: row_id, column_id and exactly one typed value key.
type ListCell map[string]any

type filesListResponse struct {
	baseResponse
	Files  []ListFile `json:"files"`
	Paging struct {
		Page  int `json:"page"`
		Pages int `json:"pages"`
	} `json:"paging"`
}

type ListsRecordsListResponse struct {
	baseResponse
	Records []ListRecord `json:"records"`
}

func (cl *Client) postLists(ctx context.Context, method string, form url.Values, out interface{ validate(string) error }) error {
	ctx, task := trace.NewTask(ctx, method)
	defer task.End()

	form.Set("token", cl.token)
	for k, v := range values(webclientReason("lists-api/"+method), true) {
		form[k] = v
	}
	resp, err := cl.PostForm(ctx, method, form)
	if err != nil {
		return err
	}
	if err := cl.ParseResponse(out, resp); err != nil {
		return err
	}
	return out.validate(method)
}

func (cl *Client) ListsList(ctx context.Context, page, count int) ([]ListFile, int, error) {
	var r filesListResponse
	form := url.Values{"types": {"lists"}, "page": {strconv.Itoa(page)}, "count": {strconv.Itoa(count)}}
	if err := cl.postLists(ctx, "files.list", form, &r); err != nil {
		return nil, 0, err
	}
	return r.Files, r.Paging.Pages, nil
}

type fileInfoResponse struct {
	baseResponse
	File ListFile `json:"file"`
}

func (cl *Client) ListsInfo(ctx context.Context, listID string) (ListFile, error) {
	var r fileInfoResponse
	if err := cl.postLists(ctx, "files.info", url.Values{"file": {listID}}, &r); err != nil {
		return ListFile{}, err
	}
	return r.File, nil
}

func (cl *Client) ListsRecordsList(ctx context.Context, listID string, limit int, cursor string) (ListsRecordsListResponse, error) {
	var r ListsRecordsListResponse
	form := url.Values{"list_id": {listID}, "limit": {strconv.Itoa(limit)}}
	if cursor != "" {
		form.Set("cursor", cursor)
	}
	err := cl.postLists(ctx, "lists.records.list", form, &r)
	return r, err
}

type listsRecordResponse struct {
	baseResponse
	Record ListRecord `json:"record"`
}

// ListsRecordsCreate adds a row; each initial field carries column_id and one typed value key.
func (cl *Client) ListsRecordsCreate(ctx context.Context, listID string, initialFields []ListCell) (ListRecord, error) {
	form := url.Values{"list_id": {listID}}
	if len(initialFields) > 0 {
		b, err := json.Marshal(initialFields)
		if err != nil {
			return ListRecord{}, err
		}
		form.Set("initial_fields", string(b))
	}
	var r listsRecordResponse
	err := cl.postLists(ctx, "lists.records.create", form, &r)
	return r.Record, err
}

func (cl *Client) ListsCellsUpdate(ctx context.Context, listID string, cells []ListCell) error {
	b, err := json.Marshal(cells)
	if err != nil {
		return err
	}
	var r baseResponse
	return cl.postLists(ctx, "lists.cells.update", url.Values{"list_id": {listID}, "cells": {string(b)}}, &r)
}

func (cl *Client) ListsRecordsDelete(ctx context.Context, listID string, rowIDs []string) error {
	b, err := json.Marshal(rowIDs)
	if err != nil {
		return err
	}
	var r baseResponse
	return cl.postLists(ctx, "lists.records.deleteMultiple", url.Values{"list_id": {listID}, "ids": {string(b)}}, &r)
}

type listsCreateResponse struct {
	baseResponse
	List ListFile `json:"list"`
}

// ListsCreate makes a new List private to the user; todo adds the Completed, Assignee and Due Date columns.
func (cl *Client) ListsCreate(ctx context.Context, name string, todo bool) (ListFile, error) {
	var r listsCreateResponse
	if err := cl.postLists(ctx, "lists.create", url.Values{"name": {strings.TrimSpace(name)}}, &r); err != nil {
		return ListFile{}, err
	}
	if !todo {
		return r.List, nil
	}
	var t listsCreateResponse
	if err := cl.postLists(ctx, "lists.setupTodos", url.Values{"list_id": {r.List.ID}}, &t); err != nil {
		return r.List, err
	}
	return t.List, nil
}

func setOptions(form url.Values, options map[string]any) error {
	if options == nil {
		return nil
	}
	b, err := json.Marshal(options)
	if err != nil {
		return err
	}
	form.Set("options", string(b))
	return nil
}

// ListsColumnsCreate adds a column; nil options take Slack's defaults for the type.
func (cl *Client) ListsColumnsCreate(ctx context.Context, listID, name, colType string, options map[string]any) (ListFile, error) {
	form := url.Values{"list_id": {listID}, "name": {name}, "type": {colType}}
	if err := setOptions(form, options); err != nil {
		return ListFile{}, err
	}
	var r listsCreateResponse
	err := cl.postLists(ctx, "lists.columns.create", form, &r)
	return r.List, err
}

// ListsColumnsUpdate changes the column with this key; empty name or type and nil options stay as they are.
func (cl *Client) ListsColumnsUpdate(ctx context.Context, listID, key, name, colType string, options map[string]any) (ListFile, error) {
	form := url.Values{"list_id": {listID}, "key": {key}}
	if name != "" {
		form.Set("name", name)
	}
	if colType != "" {
		form.Set("type", colType)
	}
	if err := setOptions(form, options); err != nil {
		return ListFile{}, err
	}
	var r listsCreateResponse
	err := cl.postLists(ctx, "lists.columns.update", form, &r)
	return r.List, err
}

func (cl *Client) ListsColumnsDelete(ctx context.Context, listID, key string) error {
	var r baseResponse
	return cl.postLists(ctx, "lists.columns.delete", url.Values{"list_id": {listID}, "key": {key}}, &r)
}

// ListsViewsUpdateColumn changes one column of a view: {"key", "position": index} moves it,
// {"key", "should_wrap_text": bool} wraps it. The system All items view takes nothing else.
func (cl *Client) ListsViewsUpdateColumn(ctx context.Context, listID, viewID string, column map[string]any) (ListFile, error) {
	b, err := json.Marshal(column)
	if err != nil {
		return ListFile{}, err
	}
	var r listsCreateResponse
	err = cl.postLists(ctx, "lists.views.update", url.Values{"list_id": {listID}, "id": {viewID}, "column": {string(b)}}, &r)
	return r.List, err
}
