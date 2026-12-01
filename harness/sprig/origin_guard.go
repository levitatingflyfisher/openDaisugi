package sprig

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

// AllowRestrictedOriginModelsEnv unlocks restricted-origin model weights when
// set to 1, true, yes, or on. By default OriginGuard fails closed.
const AllowRestrictedOriginModelsEnv = "DAISUGI_ALLOW_RESTRICTED_ORIGIN_MODELS"

// RecommendedLocalModels names the default non-Chinese open-weight local models
// recommended across sprig and openDaisugi.
var RecommendedLocalModels = []string{
	"gemma4:e4b (Google Gemma 4 E4B-it, Apache 2.0, native image + audio)",
	"llama-4-scout / llama-3.2-vision (Meta Llama Vision)",
	"pixtral (Mistral Pixtral)",
	"moonshine-v2 (Useful Sensors, MIT, STT)",
	"parakeet-tdt-0.6b-v2 (NVIDIA, CC-BY-4.0, STT)",
	"piper / kokoro (local TTS)",
}

// RecommendedVLAModels names the default Western and open-weight Vision-Language-Action
// checkpoints for digital GUI control and physical edge robotics.
var RecommendedVLAModels = []string{
	"lerobot/smolvla_base (Hugging Face SmolVLA 450M, Apache-2.0, edge robotics)",
	"openvla/openvla-7b-oft (OpenVLA-OFT, Apache-2.0, parallel action chunking)",
	"physical-intelligence/pi0.5 (OpenPi pi0.5, Apache-2.0, generalist robotics)",
	"google/gemma-4-e4b-it (Google Gemma 4 E4B, Apache-2.0, local GUI vision)",
	"gemini-2.5-flash / claude-sonnet-4-5 (frontier GUI vision)",
}

type restrictedOriginRule struct {
	label   string
	pattern *regexp.Regexp
}

var restrictedOriginRules = []restrictedOriginRule{
	{label: "qwen", pattern: regexp.MustCompile(`(?i)qwen`)},
	{label: "deepseek", pattern: regexp.MustCompile(`(?i)deepseek`)},
	{label: "minicpm", pattern: regexp.MustCompile(`(?i)minicpm`)},
	{label: "internvl", pattern: regexp.MustCompile(`(?i)internvl`)},
	{label: "hunyuan", pattern: regexp.MustCompile(`(?i)hunyuan`)},
	{label: "chatglm", pattern: regexp.MustCompile(`(?i)chatglm`)},
	{label: "glm", pattern: regexp.MustCompile(`(?i)(^|[^a-z])glm([^a-z]|$)`)},
	{label: "baichuan", pattern: regexp.MustCompile(`(?i)baichuan`)},
	{label: "yi-", pattern: regexp.MustCompile(`(?i)(^|[^a-z])yi-`)},
	{label: "moonshot", pattern: regexp.MustCompile(`(?i)moonshot`)},
	{label: "kimi", pattern: regexp.MustCompile(`(?i)(^|[^a-z])kimi([^a-z]|$)`)},
	{label: "doubao", pattern: regexp.MustCompile(`(?i)doubao`)},
	{label: "ernie", pattern: regexp.MustCompile(`(?i)(^|[^a-z])ernie([^a-z]|$)`)},
	{label: "sparkdesk", pattern: regexp.MustCompile(`(?i)sparkdesk`)},
	{label: "stepfun", pattern: regexp.MustCompile(`(?i)stepfun`)},
	{label: "sensechat", pattern: regexp.MustCompile(`(?i)sensechat`)},
	{label: "ui-tars", pattern: regexp.MustCompile(`(?i)ui[-_]?tars`)},
	{label: "autoglm", pattern: regexp.MustCompile(`(?i)autoglm`)},
	{label: "cogagent", pattern: regexp.MustCompile(`(?i)cogagent`)},
	{label: "seed-vla", pattern: regexp.MustCompile(`(?i)(^|[^a-z])seed[-_](vl|vla|1\.5|2)`)},
}

// OriginGuard enforces the default fail-closed non-Chinese model weight policy.
type OriginGuard struct {
	AllowRestricted bool
	Getenv          func(string) string
}

// RestrictedOriginAllowed returns true only when either the explicit CLI flag
// or DAISUGI_ALLOW_RESTRICTED_ORIGIN_MODELS=1 (or true/yes/on) is enabled.
func RestrictedOriginAllowed(flagAllow bool, getenv func(string) string) bool {
	if flagAllow {
		return true
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	v := strings.ToLower(strings.TrimSpace(getenv(AllowRestrictedOriginModelsEnv)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

// MatchRestrictedOrigin reports whether model matches a restricted-origin model
// identifier, returning the matched family label and true when matched.
func MatchRestrictedOrigin(model string) (string, bool) {
	trimmed := strings.TrimSpace(model)
	if trimmed == "" {
		return "", false
	}
	for _, rule := range restrictedOriginRules {
		if rule.pattern.MatchString(trimmed) {
			return rule.label, true
		}
	}
	return "", false
}

// Check validates model against the fail-closed OriginGuard policy.
func (g OriginGuard) Check(model string) error {
	if RestrictedOriginAllowed(g.AllowRestricted, g.Getenv) {
		return nil
	}
	matched, restricted := MatchRestrictedOrigin(model)
	if !restricted {
		return nil
	}
	return fmt.Errorf(
		"OriginGuard blocked model %q (matched restricted-origin family %q): "+
			"Chinese-origin model weights are disabled by default for workplace compliance. "+
			"Use a non-Chinese open-weight model (such as gemma4:e4b, llama-4-scout, llama-3.2-vision, or pixtral), "+
			"or explicitly opt in with --allow-restricted-origin-weights or %s=1",
		strings.TrimSpace(model), matched, AllowRestrictedOriginModelsEnv,
	)
}

// CheckModelOrigin validates model with the default environment lookup.
func CheckModelOrigin(model string, allowRestricted bool) error {
	return (OriginGuard{AllowRestricted: allowRestricted}).Check(model)
}
