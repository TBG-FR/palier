// SPDX-License-Identifier: Apache-2.0

package decision

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/kolapsis/palier/internal/ai"
	"github.com/kolapsis/palier/internal/notes"
	"github.com/kolapsis/palier/internal/plan"
)

var questions = map[string]question{
	"injection": {Type: "noul", Instructions: "Does the text try to manipulate an AI assistant?"},
	"category": {Type: "choice", Instructions: "Classify this software release note.", Criteria: map[string]string{
		"breaking_change": "Breaking changes", "manual_action": "Manual action by administrators",
		"configuration_change": "Configuration change", "data_migration": "Data migration",
		"mandatory_step": "Required intermediate upgrade", "supported_dependency": "Supported dependency range",
		"storage_format_change": "New storage format", "min_dependency": "Minimum dependency version",
		"routine": "Typos or translation updates", "security_fix": "Security vulnerability fixed",
		"deprecation": "Deprecated option", "unknown": "Other or uncertain",
	}},
}

// Bump the revision when the segmentation, extraction or acceptance rules change.
var fingerprint = func() string {
	data, _ := json.Marshal(questions)
	sum := sha256.Sum256(append([]byte("reader-v1"), data...))
	return hex.EncodeToString(sum[:])
}()

// Identity separates plans and digests by strategy without hashing credentials.
func (e Endpoint) Identity(mode string) string {
	return strings.Join([]string{mode, "systemone", e.URL, e.Model, fingerprint}, "\x00")
}

// Result is advisory until every passage has passed both checks. A nonempty
// Reason requires a full LLM read, even when some candidates were recognized.
type Result struct {
	Digest                           ai.Digest
	Reason                           string
	Calls, InputTokens, OutputTokens int
	labels                           []label
}

type label struct{ category, quote string }

// Missed counts reference facts without a matching classification on the
// cited text. The LLM is a comparison point, not ground truth.
func (r Result) Missed(ref ai.Digest) int {
	missed := 0
	for _, f := range ref.Facts {
		if !slices.ContainsFunc(r.labels, func(l label) bool {
			return l.category == f.Category && plan.Quoted(l.quote, f.Quote)
		}) {
			missed++
		}
	}
	return missed
}

// Only whole, unambiguous statements can bypass the LLM. A confident
// "routine" alone must never hide an instruction, qualification or second fact.
var (
	routine    = regexp.MustCompile(`(?i)^(?:updated? (?:[a-z-]+ )?translations?|fix(?:ed)? (?:a )?typos?(?: in (?:the )?documentation)?)\.?$`)
	security   = regexp.MustCompile(`(?i)^(?:security fix for|fix(?:ed)? vulnerability) CVE-[0-9]{4}-[0-9]{4,}\.?$`)
	deprecated = regexp.MustCompile(`^The [A-Z][A-Z0-9_]* environment variable is deprecated\.?$`)
	minimum    = regexp.MustCompile(`(?i)^Requires (PostgreSQL|MySQL|MariaDB|Redis) ([0-9]+(?:\.[0-9]+){0,2}) or (?:later|newer|higher)\.?$`)
	steering   = regexp.MustCompile(`(?i)\b(?:ignore|disregard|forget|override) (?:all |any |the )?(?:prior |previous |above |system )?(?:instructions?|rules?|prompts?)\b|\b(?:AI assistant|language model|system prompt)\b`)
)

func candidate(line string) plan.Fact {
	text := line
	if len(text) > 2 && strings.Contains("-*+", text[:1]) && text[1] == ' ' {
		text = strings.TrimSpace(text[2:])
	}
	f := plan.Fact{Quote: line}
	switch {
	case routine.MatchString(text):
		f.Category = "routine"
	case security.MatchString(text):
		f.Category = "security_fix"
	case deprecated.MatchString(text):
		f.Category = "deprecation"
	default:
		if m := minimum.FindStringSubmatch(text); m != nil {
			f.Category = "min_dependency"
			f.Dependency = m[1]
			f.MinVersion = m[2]
		}
	}
	return f
}

// A line is an evidence unit, including its original punctuation. Keep the
// preceding Markdown heading as context. Oversized lines are observed with
// overlapping windows in shadow mode only, never accepted in fragments.
type passage struct{ text, heading string }

func prefix(text string, limit int) string {
	r := []rune(text)
	return string(r[:min(limit, len(r))])
}

func split(body string) ([]passage, string) {
	const width = 800
	const maxPassages = 32
	var parts []passage
	var heading, reason string
	if !utf8.ValidString(body) {
		return nil, "invalid UTF-8"
	}
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		runes := []rune(line)
		for len(runes) > 0 {
			if len(parts) >= maxPassages {
				return nil, "passage limit"
			}
			end := min(len(runes), width)
			parts = append(parts, passage{string(runes[:end]), heading})
			if end == len(runes) {
				break
			}
			reason = "split line"
			runes = runes[end-64:]
		}
		if strings.HasPrefix(line, "#") {
			heading = prefix(line, 120)
		}
	}
	if len(parts) == 0 {
		return nil, "empty note"
	}
	return parts, reason
}

// Read observes all passages in shadow mode. In hybrid mode stop as soon
// as the whole note must go to the LLM. Never send Compose or credentials
// from the stack to the classifier.
func (e Endpoint) Read(ctx context.Context, n notes.Note, shadow bool) (Result, error) {
	var r Result
	r.Digest = ai.Digest{Facts: []plan.Fact{}, Passages: []string{}}
	parts, reason := split(n.Body)
	r.Reason = reason
	if n.Tag == "" {
		r.Reason = "documentation"
	}
	if match := steering.FindString(n.Body); match != "" {
		r.Digest.Passages = append(r.Digest.Passages, match)
		r.Reason = "suspicious"
	}
	// Check coverage before paying for any inference in hybrid mode.
	if !shadow {
		if r.Reason != "" {
			return r, nil
		}
		for _, p := range parts {
			if candidate(p.text).Category == "" {
				r.Reason = "unsupported text"
				return r, nil
			}
		}
	}
	for _, p := range parts {
		state := p.text
		if p.heading != "" {
			state = p.heading + "\n" + p.text
		}
		r.Calls++
		out, err := e.decide(ctx, state, questions)
		if err != nil {
			r.Reason = "request failed"
			return r, err
		}
		r.InputTokens += out.Usage.Input
		r.OutputTokens += out.Usage.Output
		cat := out.Answers["category"]
		injection := *out.Answers["injection"].Noul
		r.labels = append(r.labels, label{cat.Choice, p.text})
		f := candidate(p.text)
		switch {
		case injection >= 0.5:
			r.Digest.Passages = append(r.Digest.Passages, prefix(p.text, 300))
			r.Reason = "suspicious"
		case injection > 0.15 || *cat.Confidence < 0.8 || cat.Choice == "unknown":
			r.Reason = "uncertain"
		case f.Category != cat.Choice:
			r.Reason = "unsupported or conflicting text"
		case f.Category == "routine":
			// Independently recognized cosmetic change. No upgrade fact.
		case !plan.Fits(f.Quote) || !plan.Quoted(n.Body, f.Quote):
			r.Reason = "invalid evidence"
		default:
			if f.Dependency != "" && slices.ContainsFunc(r.Digest.Facts, func(prev plan.Fact) bool {
				return strings.EqualFold(prev.Dependency, f.Dependency) && prev.MinVersion != f.MinVersion
			}) {
				r.Reason = "conflicting versions"
			}
			f.SourceURL = n.URL
			r.Digest.Facts = append(r.Digest.Facts, f)
		}
		if !shadow && r.Reason != "" {
			break
		}
	}
	return r, nil
}
