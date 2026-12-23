package zosmf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// USSFile represents a file or directory entry in USS.
type USSFile struct {
	Name   string `json:"name"`
	Mode   string `json:"mode"`
	Size   int64  `json:"size"`
	UID    int    `json:"uid"`
	User   string `json:"user"`
	GID    int    `json:"gid"`
	Group  string `json:"group"`
	MTime  string `json:"mtime"`
	Target string `json:"target,omitempty"` // symlink target
}

// ListUSSFiles lists files in a USS directory. z/OSMF does not report file tags here.
func (c *Client) ListUSSFiles(ctx context.Context, path string) ([]USSFile, error) {
	apiPath := "/zosmf/restfiles/fs?path=" + url.QueryEscape(path)

	reqURL := c.baseURL + apiPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("list USS files failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := readLimited(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading USS list response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.httpError(apiPath, resp.StatusCode, bodyBytes)
	}

	var result struct {
		Items []USSFile `json:"items"`
	}
	if err := json.Unmarshal(bodyBytes, &result); err != nil {
		return nil, fmt.Errorf("parsing USS file list response: %w", err)
	}

	return result.Items, nil
}

// ussAPIPath builds the /zosmf/restfiles/fs request path for a USS path.
// The segments are percent-encoded: a USS file name may legally contain a
// space, a '#' or a '%', and concatenating those raw produces a URL where
// everything after the '#' is read as a fragment and never reaches z/OSMF.
func ussAPIPath(path string) string {
	segments := strings.Split(path, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	return "/zosmf/restfiles/fs" + strings.Join(segments, "/")
}

// dataTypeForTag returns the X-IBM-Data-Type header value based on the file tag.
// EBCDIC-tagged files use text conversion; ASCII/UTF-8-tagged and binary files use binary.
// Untagged files default to text (z/OSMF default behaviour).
func dataTypeForTag(tag string) string {
	if tag == "b" {
		return "binary"
	}
	if strings.HasPrefix(tag, "t ") {
		cp := strings.TrimPrefix(tag, "t ")
		// Known EBCDIC code pages — use text conversion, optionally with fileEncoding
		if strings.HasPrefix(cp, "IBM-") || cp == "IBM-1047" {
			if cp != "IBM-1047" {
				return "text;fileEncoding=" + cp
			}
			return "text"
		}
		// ASCII/UTF-8 tagged — fetch as binary, content is already text
		return "binary"
	}
	return "text"
}

// fileTag asks z/OSMF for the tag of a USS file: "t IBM-1047" (EBCDIC),
// "t ISO8859-1" or "t UTF-8" (ASCII), "b" (binary). It is empty for an untagged
// file and when z/OSMF cannot tell, e.g. because the file does not exist yet.
// action is "read" or "write", for the error text.
func (c *Client) fileTag(ctx context.Context, path, action string) (string, error) {
	apiPath := ussAPIPath(path)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.baseURL+apiPath,
		strings.NewReader(`{"request":"chtag","action":"list"}`))
	if err != nil {
		return "", err
	}

	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("%s USS file failed: %w", action, err)
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := readLimited(resp.Body)
	if err != nil {
		return "", fmt.Errorf("reading response body: %w", err)
	}
	// Going on would fail again and count as another wrong password.
	if resp.StatusCode == http.StatusUnauthorized {
		return "", c.httpError(apiPath, resp.StatusCode, bodyBytes)
	}

	// One line of chtag output, e.g. "t UTF-8       T=on  /u/ibmuser/file".
	var result struct {
		Stdout []string `json:"stdout"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(bodyBytes, &result) != nil || len(result.Stdout) == 0 {
		return "", nil
	}
	fields := strings.Fields(result.Stdout[0])
	switch {
	case len(fields) > 1 && fields[0] == "t":
		return "t " + fields[1], nil
	case len(fields) > 0 && fields[0] == "b":
		return "b", nil
	}
	return "", nil
}

// ReadUSSFile reads the content of a USS file.
// tag selects the conversion (e.g. "t IBM-1047", "t UTF-8", "b"). If it is
// empty, the file's own tag is used.
func (c *Client) ReadUSSFile(ctx context.Context, path, tag string) (string, error) {
	if tag == "" {
		var err error
		if tag, err = c.fileTag(ctx, path, "read"); err != nil {
			return "", err
		}
	}
	apiPath := ussAPIPath(path)

	reqURL := c.baseURL + apiPath
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("X-IBM-Data-Type", dataTypeForTag(tag))

	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("read USS file failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := readLimited(resp.Body)
	if err != nil {
		return "", fmt.Errorf("reading response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", c.httpError(apiPath, resp.StatusCode, bodyBytes)
	}

	return string(bodyBytes), nil
}

// WriteUSSFile writes content to a USS file.
// tag selects the conversion, as for ReadUSSFile.
func (c *Client) WriteUSSFile(ctx context.Context, path, content, tag string) error {
	if tag == "" {
		var err error
		if tag, err = c.fileTag(ctx, path, "write"); err != nil {
			return err
		}
	}
	apiPath := ussAPIPath(path)

	reqURL := c.baseURL + apiPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, reqURL, strings.NewReader(content))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("X-IBM-Data-Type", dataTypeForTag(tag))

	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("write USS file failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := readLimited(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.httpError(apiPath, resp.StatusCode, bodyBytes)
	}

	return nil
}

// CreateUSSFile creates a new USS file or directory.
// fileType: "file" or "dir"
// mode: permissions string e.g. "rwxr-xr-x" (optional, defaults to "rwxr-xr-x" for dir, "rw-r--r--" for file)
func (c *Client) CreateUSSFile(ctx context.Context, path, fileType, mode string) error {
	apiPath := ussAPIPath(path)

	if mode == "" {
		if fileType == "dir" {
			mode = "rwxr-xr-x"
		} else {
			mode = "rw-r--r--"
		}
	}

	reqBody := map[string]string{
		"type": fileType,
		"mode": mode,
	}

	body, err := c.Post(ctx, apiPath, reqBody)
	if err != nil {
		return fmt.Errorf("create USS file failed: %w", err)
	}
	_ = body
	return nil
}

// DeleteUSSFile deletes a USS file or directory.
// recursive: if true, delete non-empty directories recursively
func (c *Client) DeleteUSSFile(ctx context.Context, path string, recursive bool) error {
	apiPath := ussAPIPath(path)

	reqURL := c.baseURL + apiPath
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, reqURL, nil)
	if err != nil {
		return err
	}

	if recursive {
		req.Header.Set("X-IBM-Option", "recursive")
	}

	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("delete USS file failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	bodyBytes, err := readLimited(resp.Body)
	if err != nil {
		return fmt.Errorf("reading response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return c.httpError(apiPath, resp.StatusCode, bodyBytes)
	}

	return nil
}
