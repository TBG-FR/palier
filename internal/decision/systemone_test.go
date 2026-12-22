// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSystemOne(t *testing.T) {
	questions := map[string]question{
		"risk":   {Type: "noul", Instructions: "Important?"},
		"change": {Type: "choice", Instructions: "What changed?", Criteria: map[string]string{"fix": "Bug fix", "unknown": "Other"}},
	}
	const valid = `{"model":"resolved","answers":{"risk":{"type":"noul","noul":0.92},"change":{"type":"choice","choice":"fix","confidence":0.86,"probabilities":{"fix":0.9,"unknown":0.1}}},"usage":{"input_tokens":43,"output_tokens":0}}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"ok", 200, valid}, {"unauthorized", 401, "private input"}, {"oversize", 200, valid + strings.Repeat(" ", 1<<20)},
		{"truncated", 422, `{"code":"STATE_TRUNCATED"}`}, {"partial", 200, strings.Replace(valid, `"model"`, `"state_truncated":true,"model"`, 1)},
		{"broken", 200, "{"}, {"wrong type", 200, strings.Replace(valid, "noul", "score", 1)},
		{"missing", 200, strings.Replace(valid, "risk", "irrelevant", 1)}, {"null", 200, strings.Replace(valid, "0.92", "null", 1)},
		{"invalid", 200, strings.Replace(valid, "0.92", "1.1", 1)}, {"unknown value", 200, strings.Replace(valid, "fix", "invented", 1)},
		{"missing probability", 200, strings.Replace(valid, "0.1", "null", 1)}, {"bad sum", 200, strings.Replace(valid, "0.1", "0.2", 1)},
		{"wrong winner", 200, strings.Replace(valid, `"choice":"fix"`, `"choice":"unknown"`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var in struct {
					Model, State string
					Questions    map[string]question
				}
				if r.Method != "POST" || r.URL.Path != "/v1/systemone" || r.Header.Get("Authorization") != "Bearer key" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Model != "alias" || in.State != "private input" || in.Questions["change"].Criteria["fix"] != "Bug fix" || in.Questions["risk"].Type != "noul" {
					t.Error("wrong request")
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			out, err := (Endpoint{URL: srv.URL + "/v1", Model: "alias", Key: "key", Timeout: time.Second}).decide(t.Context(), "private input", questions)
			if tc.name == "ok" {
				if err != nil || out.Usage.Input != 43 || *out.Answers["risk"].Noul != 0.92 {
					t.Fatalf("answer: %+v %v", out, err)
				}
			} else if err == nil || strings.Contains(err.Error(), "private input") || len(out.Answers) > 0 {
				t.Fatalf("unsafe response: %+v %v", out, err)
			}
			if (tc.name == "truncated" || tc.name == "partial") && !errors.Is(err, errTruncated) {
				t.Errorf("truncation: %v", err)
			}
		})
	}
}

func TestTimeoutAndRedirect(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected authorization")
		}
		switch r.URL.Path {
		case "/slow/systemone":
			time.Sleep(50 * time.Millisecond)
		case "/redirect/systemone":
			http.Redirect(w, r, "/other", 307)
		default:
			t.Error("followed redirect")
		}
	}))
	defer srv.Close()
	ep := Endpoint{URL: srv.URL + "/slow", Timeout: 10 * time.Millisecond}
	if _, err := ep.decide(t.Context(), "text", nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("timeout: %v", err)
	}
	ep.URL, ep.Timeout = srv.URL+"/redirect", time.Second
	if _, err := ep.decide(t.Context(), "text", nil); err == nil {
		t.Error("accepted redirect")
	}
}
