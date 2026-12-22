// SPDX-License-Identifier: Apache-2.0

// Package decision reads untrusted release notes with typed System One questions.
package decision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"time"
)

// Endpoint is a Jev-compatible base URL (including /v1), not a chat endpoint.
type Endpoint struct {
	URL, Model, Key string
	Timeout         time.Duration
}

type question struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria,omitempty"`
}

type answer struct {
	Type          string              `json:"type"`
	Noul          *float64            `json:"noul"`
	Choice        string              `json:"choice"`
	Confidence    *float64            `json:"confidence"`
	Probabilities map[string]*float64 `json:"probabilities"`
}

type response struct {
	Model   string            `json:"model"`
	Answers map[string]answer `json:"answers"`
	Usage   struct {
		Input  int `json:"input_tokens"`
		Output int `json:"output_tokens"`
	} `json:"usage"`
	Truncated bool `json:"state_truncated"`
}

var errTruncated = errors.New("System One: state truncated")

// Do not forward note text or credentials through redirects, or log error bodies
// that may repeat the input. Reject partial answers even on a successful HTTP call.
func (e Endpoint) decide(ctx context.Context, state string, questions map[string]question) (response, error) {
	var out response
	body, err := json.Marshal(map[string]any{"model": e.Model, "state": state, "questions": questions})
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.URL+"/systemone", bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	if e.Key != "" {
		req.Header.Set("Authorization", "Bearer "+e.Key)
	}
	client := http.Client{Timeout: e.Timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return out, err
	}
	if res.StatusCode == http.StatusUnprocessableEntity {
		var problem struct{ Code string }
		if json.Unmarshal(raw, &problem) == nil && problem.Code == "STATE_TRUNCATED" {
			return out, errTruncated
		}
	}
	if res.StatusCode != http.StatusOK {
		return out, fmt.Errorf("System One: HTTP %d", res.StatusCode)
	}
	if len(raw) > limit || json.Unmarshal(raw, &out) != nil {
		return response{}, errors.New("System One: invalid response")
	}
	if out.Truncated {
		return response{}, errTruncated
	}
	if out.Model == "" || len(out.Answers) != len(questions) {
		return response{}, errors.New("System One: incomplete response")
	}
	for id, q := range questions {
		if !out.Answers[id].valid(q) {
			return response{}, fmt.Errorf("System One: invalid answer for %s", id)
		}
	}
	return out, nil
}

func (a answer) valid(q question) bool {
	probability := func(v *float64) bool { return v != nil && *v >= 0 && *v <= 1 }
	if a.Type != q.Type {
		return false
	}
	if q.Type == "noul" {
		return probability(a.Noul)
	}
	if q.Type != "choice" || !probability(a.Confidence) || len(a.Probabilities) != len(q.Criteria) {
		return false
	}
	selected := a.Probabilities[a.Choice]
	if !probability(selected) {
		return false
	}
	sum := 0.0
	for option := range q.Criteria {
		p := a.Probabilities[option]
		if !probability(p) || *p > *selected {
			return false
		}
		sum += *p
	}
	// The wire probabilities are rounded.
	return math.Abs(sum-1) < 0.01
}
