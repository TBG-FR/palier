// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Listen != "" || c.ScanInterval != time.Hour || c.Maturation != 72*time.Hour || c.StableSeconds != 60 || c.Auto != "all" || c.AIModel != "claude-sonnet-5-5" || c.AITimeout != 30*time.Minute {
		t.Fatalf("defaults: %+v", c)
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	_, err := Load(env(map[string]string{"PALIER_AUTO": "major", "PALIER_SCAN_INTERVAL": "soon", "PALIER_STABLE_SECONDS": "0"}))
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, name := range []string{"PALIER_AUTO", "PALIER_SCAN_INTERVAL", "PALIER_STABLE_SECONDS"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("error does not name %s: %v", name, err)
		}
	}
}

func TestOIDC(t *testing.T) {
	c, err := Load(env(map[string]string{"PALIER_OIDC_ISSUER": "https://auth.example/application/o/palier/", "PALIER_OIDC_CLIENT_ID": "palier", "PALIER_OIDC_ADMINS": " palier-admins , @example.com,"}))
	if err != nil || len(c.OIDCAdmins) != 2 || c.OIDCAdmins[1] != "@example.com" {
		t.Fatalf("%v %q", err, c.OIDCAdmins)
	}
	for issuer, ok := range map[string]bool{"http://10.10.50.10:8090/palier": true, "http://localhost:9000": true, "http://auth.example": false, "auth.example": false} {
		_, err := Load(env(map[string]string{"PALIER_OIDC_ISSUER": issuer, "PALIER_OIDC_CLIENT_ID": "palier", "PALIER_OIDC_ADMINS": "a"}))
		if (err == nil) != ok {
			t.Errorf("issuer %s: %v", issuer, err)
		}
	}
	_, err = Load(env(map[string]string{"PALIER_OIDC_ISSUER": "https://auth.example"}))
	for _, name := range []string{"PALIER_OIDC_CLIENT_ID", "PALIER_OIDC_ADMINS"} {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("missing %s not reported: %v", name, err)
		}
	}
}

func TestHookSecret(t *testing.T) {
	for secret, ok := range map[string]bool{strings.Repeat("ab", 16): true, "short": false, strings.Repeat("a", 31) + "/": false} {
		if _, err := Load(env(map[string]string{"PALIER_REGISTRY_WEBHOOK_SECRET": secret})); (err == nil) != ok {
			t.Errorf("%q: %v", secret, err)
		}
	}
}

func TestListen(t *testing.T) {
	for in, want := range map[string]string{"8080": ":8080", ":8080": ":8080", "127.0.0.1:9000": "127.0.0.1:9000", "": ""} {
		c, err := Load(env(map[string]string{"PALIER_LISTEN": in}))
		if err != nil || c.Listen != want {
			t.Errorf("%q: %q %v", in, c.Listen, err)
		}
	}
	if _, err := Load(env(map[string]string{"PALIER_LISTEN": "localhost"})); err == nil || !strings.Contains(err.Error(), "PALIER_LISTEN") {
		t.Errorf("an address without port: %v", err)
	}
}

func TestAIProvider(t *testing.T) {
	c, err := Load(env(map[string]string{"PALIER_AI_PROVIDER": "openai", "PALIER_AI_URL": "http://ollama:11434/v1/", "PALIER_AI_MODEL": "qwen3:8b"}))
	if err != nil || !c.AI || c.AIURL != "http://ollama:11434/v1" {
		t.Fatalf("local model: %+v %v", c, err)
	}
	if c, _ := Load(env(nil)); c.AI {
		t.Error("anthropic without key must leave the AI off")
	}
	for _, bad := range []map[string]string{
		{"PALIER_AI_PROVIDER": "openai", "PALIER_AI_MODEL": "gpt-5"},
		{"PALIER_AI_PROVIDER": "openai", "PALIER_AI_URL": "http://ollama:11434/v1"},
		{"PALIER_AI_PROVIDER": "openai", "PALIER_AI_URL": "ollama:11434", "PALIER_AI_MODEL": "m"},
		{"PALIER_AI_PROVIDER": "mistral"},
		{"PALIER_AI_URL": "http://x/v1"},
	} {
		if _, err := Load(env(bad)); err == nil || !strings.Contains(err.Error(), "PALIER_AI_") {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

func TestChats(t *testing.T) {
	c, err := Load(env(map[string]string{
		"PALIER_NTFY_URL":       "http://ntfy/palier",
		"PALIER_NTFY_LEVEL":     "alert",
		"PALIER_TELEGRAM_URL":   "https://api.telegram.org/bot1:abc/sendMessage?chat_id=-100",
		"PALIER_WEBHOOK_URL":    "https://hooks.example/x",
		"PALIER_WEBHOOK_SECRET": "s",
	}))
	if err != nil || len(c.Chats) != 2 || c.Chats[0].Type != "ntfy" || c.Chats[0].Level != "alert" || c.Chats[1].Level != "info" {
		t.Fatalf("%+v %v", c.Chats, err)
	}
	for _, bad := range []map[string]string{
		{"PALIER_SLACK_URL": "http://hooks.slack.com/services/x"},
		{"PALIER_DISCORD_URL": "discord.com/api/webhooks/1/x"},
		{"PALIER_TELEGRAM_URL": "https://api.telegram.org/bot1:abc/sendMessage"},
		{"PALIER_NTFY_URL": "https://ntfy.sh/x", "PALIER_NTFY_LEVEL": "all"},
		{"PALIER_WEBHOOK_SECRET": "s"},
	} {
		if _, err := Load(env(bad)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestBackup(t *testing.T) {
	for to, ok := range map[string]bool{"offsite:palier": true, "minio:": true, "sftp-lab:/srv/backups": true, ":s3,access_key_id=secret:bucket": false, "/var/backups": false, "-v:x": false} {
		if _, err := Load(env(map[string]string{"PALIER_BACKUP_TO": to})); (err == nil) != ok {
			t.Errorf("%q: %v", to, err)
		}
	}
	if c, err := Load(env(nil)); err != nil || c.BackupKeep != 7 {
		t.Fatalf("default keep: %v %d", err, c.BackupKeep)
	}
	if _, err := Load(env(map[string]string{"PALIER_BACKUP_KEEP": "0"})); err == nil || !strings.Contains(err.Error(), "PALIER_BACKUP_KEEP") {
		t.Fatalf("keep 0: %v", err)
	}
}

func TestAIConcurrency(t *testing.T) {
	for value, want := range map[string]int{"": 4, "1": 1, "0": -1, "65": -1, "bad": -1} {
		c, err := Load(env(map[string]string{"PALIER_AI_CONCURRENCY": value}))
		if want < 0 && err == nil || want >= 0 && (err != nil || c.AIConcurrency != want) {
			t.Errorf("%q: %d %v", value, c.AIConcurrency, err)
		}
	}
}

func TestDecisionModes(t *testing.T) {
	c, err := Load(env(map[string]string{"PALIER_DECISION_URL": "invalid"}))
	if err != nil || c.Planner != "llm" || c.Decision.URL != "" {
		t.Fatal("default enabled classifier")
	}
	for _, mode := range []string{"shadow", "hybrid"} {
		vars := map[string]string{"PALIER_PLANNER": mode, "PALIER_AI_KEY": "llm-key", "PALIER_DECISION_URL": "http://ollaya:11435/v1/", "PALIER_DECISION_MODEL": "decima:small"}
		c, err = Load(env(vars))
		if err != nil || c.Decision.Model != "decima:small" || c.Decision.Key != "" || c.Decision.URL != "http://ollaya:11435/v1" || c.Decision.Timeout != 30*time.Second || c.DecisionConcurrency != 1 {
			t.Fatalf("mode %s: %+v %v", mode, c, err)
		}
		for name, invalid := range map[string][]string{
			"PALIER_PLANNER": {"decision", "bad"}, "PALIER_AI_KEY": {""}, "PALIER_DECISION_PROVIDER": {"openai"},
			"PALIER_DECISION_URL":   {"", "https://key@host/v1", "http://example.org/v1", "https://api.example.org/?secret", "https://example.org/#token"},
			"PALIER_DECISION_MODEL": {""}, "PALIER_DECISION_TIMEOUT": {"0"}, "PALIER_DECISION_CONCURRENCY": {"0", "abc"},
		} {
			for _, value := range invalid {
				old := vars[name]
				vars[name] = value
				if _, err := Load(env(vars)); err == nil {
					t.Errorf("%s accepted %s=%q", mode, name, value)
				}
				vars[name] = old
			}
		}
	}
}
