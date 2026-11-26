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
}

type ListColumnOptions struct {
	Choices []ListChoice `json:"choices,omitempty"`
}

type ListColumn struct {
	ID        string             `json:"id"`
	Name      string             `json:"name"`
	Key       string             `json:"key"`
	Type      string             `json:"type"`
	IsPrimary bool               `json:"is_primary_column"`
	Options   *ListColumnOptions `json:"options,omitempty"`
}

type ListFile struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	User         string `json:"user"`
	Created      int64  `json:"created"`
	Permalink    string `json:"permalink"`
	ListMetadata struct {
		Schema []ListColumn `json:"schema"`
	} `json:"list_metadata"`
	ListLimits struct {
		RowCount int `json:"row_count"`
	} `json:"list_limits"`
}

type ListMessageRef struct {
	Value string `json:"value"`
}

type ListField struct {
	ColumnID string           `json:"column_id"`
	Key      string           `json:"key"`
	Text     string           `json:"text,omitempty"`
	Value    json.RawMessage  `json:"value,omitempty"`
	Checkbox *bool            `json:"checkbox,omitempty"`
	User     []string         `json:"user,omitempty"`
	Date     []string         `json:"date,omitempty"`
	Select   []string         `json:"select,omitempty"`
	Number   []float64        `json:"number,omitempty"`
	Rating   []float64        `json:"rating,omitempty"`
	Message  []ListMessageRef `json:"message,omitempty"`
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
