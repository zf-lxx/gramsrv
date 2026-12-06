package config

import (
	"strings"
	"testing"
	"time"
)

func TestASRNormalizedKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		cfg  Config
		want string
	}{
		{name: "nothing configured", cfg: Config{}, want: ASRKindNone},
		{name: "local url only", cfg: Config{ASRURL: "http://asr:9000"}, want: ASRKindLocal},
		{name: "openai base url", cfg: Config{ASRBaseURL: "https://api.groq.com/openai/v1"}, want: ASRKindOpenAI},
		{name: "openai api key only", cfg: Config{ASRAPIKey: "gsk"}, want: ASRKindOpenAI},
		{name: "base url wins over local url", cfg: Config{ASRURL: "http://asr:9000", ASRBaseURL: "https://api.groq.com/openai/v1"}, want: ASRKindOpenAI},
		{name: "explicit local wins over base url", cfg: Config{ASRKind: "local", ASRURL: "http://asr:9000", ASRBaseURL: "https://api.groq.com/openai/v1"}, want: ASRKindLocal},
		{name: "whisper alias", cfg: Config{ASRKind: "Whisper-Server", ASRURL: "http://asr:9000"}, want: ASRKindLocal},
		{name: "groq alias", cfg: Config{ASRKind: "groq", ASRBaseURL: "https://api.groq.com/openai/v1"}, want: ASRKindOpenAI},
		{name: "explicit local without url", cfg: Config{ASRKind: "local"}, want: ASRKindLocal},
		{name: "unknown kind is kept", cfg: Config{ASRKind: "banana", ASRURL: "http://asr:9000"}, want: "banana"},
	} {
		if got := tc.cfg.ASRNormalizedKind(); got != tc.want {
			t.Errorf("%s: ASRNormalizedKind() = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestValidateASRConfigBackends(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     Config
		wantErr string
	}{
		{name: "disabled", cfg: Config{}},
		{name: "legacy local url", cfg: Config{ASRURL: "http://asr:9000", ASRTimeout: time.Second}},
		{name: "openai complete", cfg: Config{ASRKind: "openai", ASRBaseURL: "https://api.groq.com/openai/v1", ASRAPIKey: "gsk", ASRModel: "whisper-large-v3-turbo", ASRTimeout: time.Second}},
		{name: "auto openai from base url", cfg: Config{ASRBaseURL: "https://api.groq.com/openai/v1", ASRModel: "whisper-large-v3-turbo", ASRTimeout: time.Second}},
		{name: "explicit local without url", cfg: Config{ASRKind: "local", ASRTimeout: time.Second}, wantErr: "TELESRV_ASR_URL"},
		{name: "openai without base url", cfg: Config{ASRKind: "openai", ASRModel: "m", ASRTimeout: time.Second}, wantErr: "TELESRV_ASR_BASE_URL"},
		{name: "openai without model", cfg: Config{ASRKind: "openai", ASRBaseURL: "https://api.groq.com/openai/v1", ASRTimeout: time.Second}, wantErr: "TELESRV_ASR_MODEL"},
		{name: "unknown kind", cfg: Config{ASRKind: "banana", ASRURL: "http://asr:9000", ASRTimeout: time.Second}, wantErr: "TELESRV_ASR_KIND"},
		{name: "non positive timeout", cfg: Config{ASRURL: "http://asr:9000"}, wantErr: "TELESRV_ASR_TIMEOUT"},
		{name: "relative base url", cfg: Config{ASRKind: "openai", ASRBaseURL: "api.groq.com", ASRModel: "m", ASRTimeout: time.Second}, wantErr: "TELESRV_ASR_BASE_URL"},
		{name: "userinfo in base url", cfg: Config{ASRKind: "openai", ASRBaseURL: "https://user:secret@api.groq.com/openai/v1", ASRModel: "m", ASRTimeout: time.Second}, wantErr: "TELESRV_ASR_BASE_URL"},
		{name: "unparsable local url", cfg: Config{ASRURL: "http://asr:9000/\x7f", ASRTimeout: time.Second}, wantErr: "TELESRV_ASR_URL"},
	} {
		err := validateASRConfig(tc.cfg)
		switch {
		case tc.wantErr == "" && err != nil:
			t.Errorf("%s: unexpected error %v", tc.name, err)
		case tc.wantErr != "" && err == nil:
			t.Errorf("%s: error = nil, want one mentioning %s", tc.name, tc.wantErr)
		case tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr):
			t.Errorf("%s: error %v does not mention %s", tc.name, err, tc.wantErr)
		}
	}
}

func TestLoadASRProviderEnvironment(t *testing.T) {
	disableDefaultConfigFile(t)
	t.Setenv("TELESRV_ASR_KIND", "OpenAI")
	t.Setenv("TELESRV_ASR_BASE_URL", "https://api.groq.com/openai/v1")
	t.Setenv("TELESRV_ASR_API_KEY", "gsk-test-key")
	t.Setenv("TELESRV_ASR_MODEL", "whisper-large-v3-turbo")
	t.Setenv("TELESRV_ASR_TIMEOUT", "90s")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ASRKind != "openai" || cfg.ASRBaseURL != "https://api.groq.com/openai/v1" ||
		cfg.ASRAPIKey != "gsk-test-key" || cfg.ASRModel != "whisper-large-v3-turbo" ||
		cfg.ASRTimeout != 90*time.Second {
		t.Fatalf("ASR provider config = kind %q base %q key %q model %q timeout %v",
			cfg.ASRKind, cfg.ASRBaseURL, cfg.ASRAPIKey, cfg.ASRModel, cfg.ASRTimeout)
	}
	if got := cfg.ASRNormalizedKind(); got != ASRKindOpenAI {
		t.Fatalf("ASRNormalizedKind() = %q, want %q", got, ASRKindOpenAI)
	}
}

func TestLoadRejectsIncompleteASRProvider(t *testing.T) {
	disableDefaultConfigFile(t)
	t.Setenv("TELESRV_ASR_KIND", "openai")
	t.Setenv("TELESRV_ASR_BASE_URL", "https://api.groq.com/openai/v1")
	t.Setenv("TELESRV_ASR_MODEL", "")
	if _, err := Load(); err == nil {
		t.Fatal("openai ASR kind without TELESRV_ASR_MODEL was accepted")
	}
}

func TestLoadRejectsUnknownASRKind(t *testing.T) {
	disableDefaultConfigFile(t)
	t.Setenv("TELESRV_ASR_KIND", "banana")
	t.Setenv("TELESRV_ASR_URL", "http://asr:9000")
	if _, err := Load(); err == nil {
		t.Fatal("unknown TELESRV_ASR_KIND was accepted")
	}
}
