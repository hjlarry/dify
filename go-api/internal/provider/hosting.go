package provider

import (
	"os"
	"strconv"
	"strings"

	"github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/provider/usecase"
)

const openAIModels = "gpt-4.1,gpt-4.1-2025-04-14,gpt-4.1-mini,gpt-4.1-mini-2025-04-14,gpt-3.5-turbo-16k,gpt-4o,gpt-4o-2024-08-06,gpt-4o-2024-11-20,gpt-4o-audio-preview-2025-06-03,gpt-4o-mini,gpt-4o-mini-2024-07-18,gpt-5-mini-2025-08-07,gpt-5-mini,gpt-5,gpt-5-2025-08-07,gpt-5-nano,gpt-5-nano-2025-08-07"

func enabled(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "true", "yes", "1", "on":
		return true
	}
	return false
}

var hostedProviders = []struct{ provider, env, secret, base, models string }{
	{"openai", "OPENAI", "openai_api_key", "openai_api_base", openAIModels},
	{"anthropic", "ANTHROPIC", "anthropic_api_key", "anthropic_api_url", "claude-opus-4-8,claude-sonnet-5-5,claude-haiku-4-5-20251001"},
	{"langgenius/gemini/google", "GEMINI", "google_api_key", "google_base_url", "gemini-2.5-flash,gemini-2.0-flash,gemini-2.0-flash-lite"},
	{"x", "XAI", "api_key", "endpoint_url", "grok-3,grok-3-mini,grok-3-mini-fast"},
	{"deepseek", "DEEPSEEK", "api_key", "endpoint_url", "deepseek-chat,deepseek-reasoner"},
	{"tongyi", "TONGYI", "dashscope_api_key", "", ""},
	{"azure_openai", "AZURE_OPENAI", "openai_api_key", "openai_api_base", "gpt-4,gpt-4o,gpt-4o-mini,gpt-4-32k,gpt-4-1106-preview,gpt-4-vision-preview,gpt-35-turbo,gpt-35-turbo-1106,gpt-35-turbo-instruct,gpt-35-turbo-16k,text-davinci-003,text-embedding-ada-002,text-embedding-3-small,text-embedding-3-large"},
}

func hosting() usecase.Hosting {
	hosting := usecase.Hosting{Offers: map[domain.ID]usecase.Offer{}, Prices: map[string]int64{}}
	for _, rate := range strings.Split(os.Getenv("HOSTED_MODEL_CREDIT_CONFIG"), ",") {
		name, raw, ok := strings.Cut(strings.TrimSpace(rate), ":")
		if !ok {
			continue
		}
		value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil {
			value = 1
		}
		hosting.Prices[strings.TrimSpace(name)] = value
	}
	for _, p := range hostedProviders {
		prefix := "HOSTED_" + p.env + "_"
		id, _ := domain.ParseID(p.provider)
		key := os.Getenv(prefix + "API_KEY")
		if key == "" {
			continue
		}
		creds := domain.Credentials{p.secret: key}
		if base := os.Getenv(prefix + "API_BASE"); base != "" && p.base != "" {
			creds[p.base] = base
		}
		if org := os.Getenv(prefix + "API_ORGANIZATION"); p.provider == "openai" && org != "" {
			creds["openai_organization"] = org
		}
		if p.provider == "tongyi" {
			creds["use_international_endpoint"] = strconv.FormatBool(enabled(prefix + "USE_INTERNATIONAL_ENDPOINT"))
		}
		offer := usecase.Offer{Credentials: creds, Unit: "credits", Models: map[string][]string{}}
		if p.provider == "azure_openai" {
			if !enabled(prefix + "ENABLED") {
				continue
			}
			offer.Unit = "times"
			offer.Models["trial"] = strings.Split(p.models, ",")
		} else {
			for _, bucket := range []string{"paid", "trial"} {
				k := prefix + strings.ToUpper(bucket) + "_"
				if !enabled(k + "ENABLED") {
					continue
				}
				names, set := os.LookupEnv(k + "MODELS")
				if !set {
					names = p.models
				}
				var models []string
				for _, n := range strings.Split(names, ",") {
					if n = strings.TrimSpace(n); n != "" {
						models = append(models, n)
					}
				}
				offer.Models[bucket] = models
			}
		}
		if len(offer.Models) > 0 {
			hosting.Offers[id] = offer
		}
	}
	for _, name := range []string{"minimax", "spark", "zhipuai"} {
		if enabled("HOSTED_" + strings.ToUpper(name) + "_ENABLED") {
			id, _ := domain.ParseID(name)
			hosting.Offers[id] = usecase.Offer{Unit: "tokens"}
		}
	}
	return hosting
}

// The Studio catalog reports configured credit flags even if the API key
// is absent. It never grants access to a hosted credential.
func trialCatalog() map[string][]string {
	catalog := map[string][]string{"": {}, "trial": {}, "paid": {}}
	for _, p := range hostedProviders {
		if p.env == "AZURE_OPENAI" {
			continue
		}
		id, _ := domain.ParseID(p.provider)
		prefix := "HOSTED_" + p.env + "_"
		paid, trial := enabled(prefix+"PAID_ENABLED"), enabled(prefix+"TRIAL_ENABLED")
		if paid {
			catalog["paid"] = append(catalog["paid"], id.String())
		}
		if trial {
			catalog["trial"] = append(catalog["trial"], id.String())
		}
		if trial || paid {
			catalog[""] = append(catalog[""], id.String())
		}
	}
	return catalog
}
