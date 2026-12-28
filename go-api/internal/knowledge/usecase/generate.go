package usecase

import (
	"cmp"
	"context"
	"regexp"
	"strings"

	"github.com/langgenius/dify/go-api/internal/knowledge/domain"
	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
)

type Generator interface {
	InvokeLLM(context.Context, provider.LLMRequest, func(provider.Chunk) error) error
}
type Question struct {
	Question string `json:"question"`
	Answer   string `json:"answer"`
}

var (
	qaStart        = regexp.MustCompile(`Q\p{Nd}+:`)
	qaPair         = regexp.MustCompile(`^\s*(.*?)\s*A\p{Nd}+:\s*`)
	answerLines    = regexp.MustCompile(`\n[\s\pZ]*`)
	reasoningBlock = regexp.MustCompile(`(?is)<think(?:\s[^<>]{0,512})?>.*?</think>`)
	reasoningTail  = regexp.MustCompile(`(?i)<think(?:\s[^<>]{0,512})?>`)
	emptyLines     = regexp.MustCompile(`\n[\s\pZ]*\n`)
)

func parseQuestions(raw string) []Question {
	pairs := []Question{}
	sections := qaStart.Split(raw, -1)
	for _, item := range sections[1:] {
		match := qaPair.FindStringSubmatchIndex(item)
		if match == nil {
			continue
		}
		q := item[match[2]:match[3]]
		answer := answerLines.ReplaceAllString(strings.TrimSpace(item[match[1]:]), "\n")
		if q != "" && answer != "" {
			pairs = append(pairs, Question{q, answer})
		}
	}
	return pairs
}

func (s *Service) generate(ctx context.Context, req provider.LLMRequest) (string, error) {
	if s.Generator == nil {
		return "", provider.ErrMissing
	}
	var b strings.Builder
	err := s.Generator.InvokeLLM(ctx, req, func(chunk provider.Chunk) error {
		text := chunk.Text()
		if b.Len()+len(text) > 4<<20 {
			return provider.ErrProtocol
		}
		b.WriteString(text)
		return nil
	})
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(b.String()), nil
}

func (s *Service) questions(ctx context.Context, a domain.Scope, text, language string) ([]Question, error) {
	m, err := s.model(ctx, a, "llm", "", "")
	if err != nil {
		return nil, err
	}
	prompt := strings.ReplaceAll(qaPrompt, "{language}", language)
	response, err := s.generate(ctx, provider.LLMRequest{Model: m, Messages: []domain.Object{
		{"role": "system", "content": prompt}, {"role": "user", "content": text}},
		Parameters: domain.Object{"temperature": 0.01, "max_tokens": 2000}})
	if err != nil {
		return nil, err
	}
	return parseQuestions(response), nil
}

func (s *Service) summarize(ctx context.Context, a domain.Scope, text, language string, config domain.Object) (string, error) {
	name, id := domain.Text(config["model_name"]), domain.Text(config["model_provider_name"])
	if name == "" || id == "" || config["enable"] != true {
		return "", domain.Invalid("Invalid summary index setting.")
	}
	m, err := s.model(ctx, a, "llm", id, name)
	if err != nil {
		return "", err
	}
	prompt := domain.Text(config["summary_prompt"])
	if prompt == "" {
		prompt = strings.ReplaceAll(defaultSummaryPrompt, "{language}", cmp.Or(language, "the same language as the input content"))
	}
	response, err := s.generate(ctx, provider.LLMRequest{Model: m, Messages: []domain.Object{{"role": "user", "content": prompt + "\n" + text}}, Parameters: domain.Object{}})
	if err != nil {
		return "", err
	}
	clean := reasoningBlock.ReplaceAllString(response, "")
	if i := reasoningTail.FindStringIndex(clean); i != nil {
		clean = clean[:i[0]]
	}
	return strings.TrimSpace(emptyLines.ReplaceAllString(clean, "\n\n")), nil
}
