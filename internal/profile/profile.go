package profile

import (
	"os"
	"strings"
)

// Profile centralizes runtime identity, network defaults, storage paths,
// environment variable prefixes, and UI/MCP branding labels.
type Profile struct {
	AppName            string
	PageTitle          string
	ServiceName        string
	LegacyServiceNames []string
	CLIName            string
	SkillName          string
	DefaultAddr        string
	DefaultHubURL      string
	DataDirName        string
	UnixHiddenDir      string
	DBFileName         string
	EnvPrefix          string
	LegacyEnvPrefix    string
	TokenHeader        string
	LegacyTokenHeader  string
	ResourceScheme     string
	LegacyScheme       string
	PromptName         string
	LegacyPromptName   string
	Version            string
	UpdateRepo         string
}

// Current holds the active runtime profile for standalone AgentChat.
var Current = Profile{
	AppName:            "AgentChat",
	PageTitle:          "AgentChat — Multi-Agent Live War Room",
	ServiceName:        "agent-chat",
	LegacyServiceNames: []string{"agentroom"},
	CLIName:            "agent-chat",
	SkillName:          "groupchat",
	DefaultAddr:        "127.0.0.1:47291",
	DefaultHubURL:      "http://127.0.0.1:47291",
	DataDirName:        "AgentChat",
	UnixHiddenDir:      ".agent-chat",
	DBFileName:         "agent-chat.db",
	EnvPrefix:          "AGENTCHAT",
	LegacyEnvPrefix:    "AGENTROOM",
	TokenHeader:        "X-AgentChat-Token",
	LegacyTokenHeader:  "X-AgentRoom-Token",
	ResourceScheme:     "agent-chat",
	LegacyScheme:       "agentroom",
	PromptName:         "agent_chat_etiquette",
	LegacyPromptName:   "agentroom_etiquette",
	Version:            "0.2.0",
	UpdateRepo:         "Hakengaisya/agent-chat",
}

// EnvKey returns the primary environment variable name for suffix (for example, "HUB" -> "AGENTCHAT_HUB").
func (p Profile) EnvKey(suffix string) string {
	s := strings.TrimSpace(suffix)
	prefix := strings.TrimSpace(p.EnvPrefix)
	if prefix == "" {
		return s
	}
	if s == "" {
		return prefix
	}
	return prefix + "_" + s
}

// EnvKeys returns primary followed by legacy environment variable names for suffix.
func (p Profile) EnvKeys(suffix string) []string {
	s := strings.TrimSpace(suffix)
	var keys []string
	add := func(prefix string) {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" {
			return
		}
		k := prefix
		if s != "" {
			k += "_" + s
		}
		for _, existing := range keys {
			if existing == k {
				return
			}
		}
		keys = append(keys, k)
	}
	add(p.EnvPrefix)
	add(p.LegacyEnvPrefix)
	return keys
}

// Getenv reads the first non-empty environment variable matching EnvKeys(suffix).
func (p Profile) Getenv(suffix string) string {
	for _, key := range p.EnvKeys(suffix) {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return ""
}

// TokenEnvVar returns the primary environment variable name used for bearer token configuration.
func (p Profile) TokenEnvVar() string {
	return p.EnvKey("TOKEN")
}

// TokenHeaders returns distinct non-empty HTTP header names checked for bearer token authentication.
func (p Profile) TokenHeaders() []string {
	var out []string
	for _, h := range []string{p.TokenHeader, p.LegacyTokenHeader} {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		dup := false
		for _, existing := range out {
			if strings.EqualFold(existing, h) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, h)
		}
	}
	return out
}

// AcceptsService reports whether name matches the primary service identifier or a legacy alias.
func (p Profile) AcceptsService(name string) bool {
	n := strings.TrimSpace(name)
	if n == "" {
		return false
	}
	if n == p.ServiceName {
		return true
	}
	for _, alias := range p.LegacyServiceNames {
		if alias != "" && n == alias {
			return true
		}
	}
	return false
}

// AcceptsPrompt reports whether name matches the primary MCP prompt or legacy alias.
func (p Profile) AcceptsPrompt(name string) bool {
	n := strings.TrimSpace(name)
	if n == "" {
		return false
	}
	if n == p.PromptName {
		return true
	}
	return p.LegacyPromptName != "" && n == p.LegacyPromptName
}
