package adapter

import (
	"context"
	"maps"
	"slices"
	"strings"

	provider "github.com/langgenius/dify/go-api/internal/provider/domain"
	"github.com/langgenius/dify/go-api/internal/workflow/engine"
	"github.com/langgenius/dify/go-api/internal/workflow/nodes"
	"github.com/langgenius/dify/go-api/internal/workflow/usecase"
)

// Audio tools add form fields for each available model. Keep the saved voice
// selectors, but validate the chosen provider and model at invocation time.
func audioFields(spec nodes.ToolSpec) []provider.Object {
	fields := []provider.Object{{"name": "model", "type": "select", "form": "form", "required": true}}
	if spec.Name != "tts" {
		return fields
	}
	voices := map[string]bool{}
	for _, params := range []engine.Fields{spec.Config, spec.Params} {
		for k := range params {
			if strings.HasPrefix(k, "voice#") {
				voices[k] = true
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(voices)) {
		fields = append(fields, provider.Object{"name": key, "type": "select", "form": "form", "required": false})
	}
	return fields
}

func (t ToolProviders) audio(ctx context.Context, tool string, args engine.Fields, emit func(provider.ToolMessage) error) error {
	fail := func(message string) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &engine.NodeError{Type: "ToolInvokeError", Message: message}
	}
	var input []byte
	typ := "tts"
	if tool == "asr" {
		file, ok := args["audio_file"].(engine.File)
		if !ok || file.Type != "audio" {
			return emit(toolText("not a valid audio file"))
		}
		if t.Files == nil {
			return fail("Audio file storage is unavailable")
		}
		var err error
		input, err = t.Files.Load(ctx, file, provider.MaxAudioBytes)
		if err != nil || len(input) == 0 || len(input) > provider.MaxAudioBytes {
			return fail("Cannot read audio file")
		}
		typ = "speech2text"
	}
	choice, _ := args["model"].(string)
	raw, name, ok := strings.Cut(choice, "#")
	id, err := provider.ParseID(raw)
	if err != nil || !ok || strings.Contains(name, "#") || t.Speech == nil {
		return fail("Invalid audio model")
	}
	resolve := usecase.BindMessageModel(t.Builtin.Owner, t.Builtin.Message, t.Resolver)
	m, err := resolve(ctx, provider.Target{Provider: id, Model: name, Type: typ})
	if err != nil || m.ID.Check(m.Identifier) != nil {
		return fail("Audio model is unavailable")
	}
	m.CreatedBy = "audio"
	if tool == "asr" {
		text, err := t.Speech.SpeechToText(ctx, m, input)
		if err != nil {
			return fail("Speech recognition failed")
		}
		return emit(toolText(text))
	}
	text, _ := args["text"].(string)
	voice, _ := args["voice#"+choice].(string)
	data, media, err := t.Speech.TextToSpeech(ctx, m, text, voice)
	if err != nil {
		return fail("Speech synthesis failed")
	}
	if err := emit(toolText("Audio generated successfully")); err != nil {
		return err
	}
	return emit(provider.ToolMessage{Type: "blob", Message: provider.Object{"blob": data}, Meta: provider.Object{"mime_type": media}})
}
