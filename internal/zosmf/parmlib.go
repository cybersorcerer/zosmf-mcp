package zosmf

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// ParmlibValidateResult is the response from the z/OSMF parmlib validate API.
type ParmlibValidateResult struct {
	Result                string           `json:"result"`
	NumberOfMembers       int              `json:"numberOfMembers"`
	NumberOfFailedMembers int              `json:"numberOfFailedMembers"`
	ParmlibDatasets       []ParmlibDataset `json:"parmlibDatasets"`
	Details               json.RawMessage  `json:"details"`
}

// ParmlibDataset represents a dataset in the parmlib concatenation.
type ParmlibDataset struct {
	Volser  string `json:"volser"`
	Dataset string `json:"dataset"`
}

// ParmlibValidateOptions controls the validate request.
type ParmlibValidateOptions struct {
	// MemberType is the parmlib type without xx suffix (e.g. "BPXPRM", "IEASYS").
	MemberType string
	// Member is an optional specific member name (e.g. "BPXPRM00").
	Member string
	// Dataset is the dataset containing the member.
	Dataset string
	// Volser is optional if the dataset is not cataloged.
	Volser string
	// LoadMember is an optional LOADxx member name for type resolution.
	LoadMember string
	// LoadDataset is the dataset containing the LOADxx member.
	LoadDataset string
	// LoadVolser is optional if LoadDataset is not cataloged.
	LoadVolser string
	// Deep enables deep validation (only valid for LOAD type).
	Deep bool
	// System is an optional remote system name in the sysplex.
	System string
	// Content is optional inline parmlib content to validate (PUT body).
	Content string
}

// The member type becomes part of the URL. Anything but a plain name could
// send the PUT to another z/OSMF service.
var parmlibType = regexp.MustCompile(`^[A-Z0-9]{1,8}$`)

// ValidateParmlib validates parmlib member syntax using the z/OSMF REST API.
func (c *Client) ValidateParmlib(ctx context.Context, opts ParmlibValidateOptions) (*ParmlibValidateResult, error) {
	memberType := strings.ToUpper(opts.MemberType)
	if !parmlibType.MatchString(memberType) {
		return nil, fmt.Errorf("invalid parmlib member type %q", opts.MemberType)
	}
	path := fmt.Sprintf("/zosmf/parmlib/v1/%s/validate", memberType)

	var params []string
	if opts.System != "" {
		params = append(params, "system="+opts.System)
	}
	if opts.Deep {
		params = append(params, "deep=true")
	}
	if opts.Member != "" {
		params = append(params, "member="+opts.Member)
		if opts.Dataset != "" {
			params = append(params, "dataset="+opts.Dataset)
		}
		if opts.Volser != "" {
			params = append(params, "volser="+opts.Volser)
		}
	} else if opts.Content == "" {
		if opts.LoadMember != "" {
			params = append(params, "memLOAD="+opts.LoadMember)
			if opts.LoadDataset != "" {
				params = append(params, "dsnLOAD="+opts.LoadDataset)
			}
			if opts.LoadVolser != "" {
				params = append(params, "volsLOAD="+opts.LoadVolser)
			}
		}
	}

	if len(params) > 0 {
		path += "?" + strings.Join(params, "&")
	}

	var (
		body []byte
		err  error
	)
	if opts.Content != "" {
		body, err = c.putRaw(ctx, path, []byte(opts.Content), "text/plain")
	} else {
		body, err = c.Put(ctx, path, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("parmlib validate: %w", err)
	}

	var result ParmlibValidateResult
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parsing parmlib validate response: %w", err)
	}
	return &result, nil
}

// putRaw performs a PUT with a raw byte body and explicit content type.
func (c *Client) putRaw(ctx context.Context, path string, body []byte, contentType string) ([]byte, error) {
	url := c.baseURL + path
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, url, strings.NewReader(string(body)))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", contentType)

	resp, err := c.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request to %s failed: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := readLimited(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading response body: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, c.httpError(path, resp.StatusCode, respBody)
	}
	return respBody, nil
}
