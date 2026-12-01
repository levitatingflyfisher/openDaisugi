package sprig

import (
	"strings"
	"testing"
)

func TestOriginGuardBlocksAllRestrictedFamiliesByDefault(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	blocked := []string{
		"qwen3-vl-8b-instruct",
		"Qwen/Qwen3-Coder-30B-A3B",
		"ollama/qwen2.5:7b",
		"deepseek-r1:14b",
		"deepseek-chat",
		"openbmb/MiniCPM-V-4_5",
		"InternVL3.5-8B",
		"hunyuan-vision",
		"THUDM/glm-4v-9b",
		"glm4:9b",
		"chatglm3-6b",
		"baichuan2-13b",
		"01-ai/yi-vl-34b",
		"yi-34b-chat",
		"moonshot-v1-8k",
		"kimi-k2.5",
		"doubao-pro-32k",
		"ernie-4.5-turbo",
		"sparkdesk-v3.5",
		"stepfun-step-2",
		"sensechat-5",
		"ByteDance-Seed/UI-TARS-1.5-7B",
		"ui-tars-7b-dpo",
		"AutoGLM-Phone-9B",
		"THUDM/cogagent-9b",
		"seed-vl-1.5",
	}
	for _, m := range blocked {
		err := CheckModelOrigin(m, false)
		if err == nil {
			t.Errorf("OriginGuard allowed restricted-origin model %q by default", m)
			continue
		}
		if !strings.Contains(err.Error(), "OriginGuard") || !strings.Contains(err.Error(), "--allow-restricted-origin-weights") {
			t.Errorf("unexpected error message for %q: %v", m, err)
		}
	}
}

func TestOriginGuardAllowsNonChineseModels(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	allowed := []string{
		"",
		"gemma4:e4b",
		"google/gemma-4-e4b-it",
		"meta-llama/llama-4-scout",
		"llama-3.2-vision:11b",
		"mistralai/pixtral-12b",
		"claude-sonnet-4-6",
		"claude-haiku-4-5",
		"gemini-3.5-flash",
		"gpt-5.1",
		"local",
		"lerobot/smolvla_base",
		"openvla/openvla-7b-oft",
		"physical-intelligence/pi0.5",
	}
	for _, m := range allowed {
		if err := CheckModelOrigin(m, false); err != nil {
			t.Errorf("OriginGuard unexpectedly blocked non-Chinese model %q: %v", m, err)
		}
	}
}

func TestOriginGuardUnlocksViaFlagOrEnvOnly(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	if err := CheckModelOrigin("qwen3-vl-8b", false); err == nil {
		t.Fatal("expected qwen3-vl-8b to fail closed by default")
	}
	if err := CheckModelOrigin("qwen3-vl-8b", true); err != nil {
		t.Fatalf("expected --allow-restricted-origin-weights to unlock qwen3-vl-8b: %v", err)
	}
	t.Setenv(AllowRestrictedOriginModelsEnv, "1")
	if err := CheckModelOrigin("deepseek-r1", false); err != nil {
		t.Fatalf("expected %s=1 to unlock deepseek-r1: %v", AllowRestrictedOriginModelsEnv, err)
	}
}

func TestDefaultNewModelEnforcesOriginGuard(t *testing.T) {
	t.Setenv(AllowRestrictedOriginModelsEnv, "")
	_, err := DefaultNewModel(ModelOptions{
		Wire:    "openai",
		BaseURL: "http://127.0.0.1:11434/v1",
		Model:   "qwen3-vl-8b",
	})
	if err == nil || !strings.Contains(err.Error(), "OriginGuard") {
		t.Fatalf("expected DefaultNewModel to block qwen3-vl-8b, got %v", err)
	}

	m, err := DefaultNewModel(ModelOptions{
		Wire:                         "openai",
		BaseURL:                      "http://127.0.0.1:11434/v1",
		Model:                        "qwen3-vl-8b",
		AllowRestrictedOriginWeights: true,
	})
	if err != nil || m == nil {
		t.Fatalf("expected DefaultNewModel to allow qwen3-vl-8b when unlocked, got m=%v err=%v", m, err)
	}

	m2, err := DefaultNewModel(ModelOptions{
		Wire:    "openai",
		BaseURL: "http://127.0.0.1:11434/v1",
		Model:   "gemma4:e4b",
	})
	if err != nil || m2 == nil {
		t.Fatalf("expected DefaultNewModel to allow gemma4:e4b by default, got m=%v err=%v", m2, err)
	}
}
