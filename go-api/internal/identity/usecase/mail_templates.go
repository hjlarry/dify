package usecase

import (
	"context"
	"embed"
	"encoding/json"
	"html/template"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/google/uuid"

	"github.com/langgenius/dify/go-api/internal/identity/domain"
)

// Derived from the pinned 1.21.1 email catalogs and shared HTML layout.
// The API and worker binaries have no dependency on the Python package.
//
//go:embed email/*
var accountTemplates embed.FS

type catalog map[string]map[string]map[string]string

var accountCopy = sync.OnceValues(func() (catalog, error) {
	data, err := accountTemplates.ReadFile("email/copy.json")
	if err != nil {
		return nil, err
	}
	var messages catalog
	err = json.Unmarshal(data, &messages)
	return messages, err
})

func mailLocale(lang string) string {
	lang = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(lang)), "_", "-")
	switch lang {
	case "zh-cn":
		return "zh-hans"
	case "zh-hk", "zh-tw":
		return "zh-hant"
	}
	return lang
}

func (m catalog) resolve(kind, lang, enabled string) (string, map[string]string) {
	en := m["en-US"][kind]
	want := mailLocale(lang)
	restricted, allowed := false, false
	for part := range strings.SplitSeq(enabled, ",") {
		if locale := mailLocale(part); locale != "" {
			restricted = true
			if locale == want {
				allowed = true
			}
		}
	}
	if !restricted || allowed {
		for locale, kinds := range m {
			if mailLocale(locale) != want {
				continue
			}
			selected := kinds[kind]
			for key := range en {
				if strings.TrimSpace(selected[key]) == "" {
					return "en-US", en
				}
			}
			return locale, selected
		}
	}
	return "en-US", en
}

type mailBrand struct {
	Title   string
	Enabled bool
}

func (c *Console) mailBrand(ctx context.Context) (mailBrand, error) {
	b := mailBrand{Title: "Dify", Enabled: c.Config.EnterpriseEnabled}
	if !b.Enabled {
		return b, nil
	}
	info, err := c.Enterprise.SystemInfo(ctx)
	if err != nil {
		return b, err
	}
	settings, _ := info["Branding"].(map[string]any)
	if title, _ := settings["applicationTitle"].(string); title != "" {
		b.Title = title
	}
	return b, nil
}

var mailPlaceholder = regexp.MustCompile(`\{[a-zA-Z_]+\}`)

func (b mailBrand) message(kind, lang, enabled, to string, values map[string]string, documents ...domain.DisabledDocuments) (domain.AccountMail, error) {
	var out domain.AccountMail
	text, err := accountCopy()
	if err != nil {
		return out, err
	}
	locale, messages := text.resolve(kind, lang, enabled)
	if messages["subject"] == "" {
		return out, domain.ErrUnavailable
	}
	direction := "ltr"
	if strings.HasPrefix(locale, "ar-") {
		direction = "rtl"
	}
	localized := make(map[string]string, len(messages))
	for key, message := range messages {
		if kind == "document_clean_notify" && key == "knowledge_detail" {
			continue
		}
		localized[key] = mailPlaceholder.ReplaceAllStringFunc(message, func(field string) string {
			name := field[1 : len(field)-1]
			switch name {
			case "application_title":
				return b.Title
			case "to":
				return to
			}
			v, ok := values[name]
			if !ok {
				err = domain.ErrUnavailable
			}
			return v
		})
	}
	if err != nil {
		return out, err
	}
	switch kind {
	case "owner_transfer_old_notify":
		kind = "owner_transfer_new_notify"
	case "change_email_old":
		kind = "change_email_new"
	}
	var details []string
	for _, d := range documents {
		details = append(details, strings.NewReplacer("{{dataset_name}}", d.Dataset, "{{document_count}}", strconv.Itoa(d.Count)).Replace(messages["knowledge_detail"]))
	}
	if kind == "change_email_new" {
		key := "details"
		if b.Enabled {
			key = "branded_details"
		}
		details = strings.Split(localized[key], "\n")
	}
	tpl, err := template.New("base.html").Option("missingkey=error").ParseFS(accountTemplates, "email/base.html", "email/"+kind+".html")
	if err != nil {
		return out, err
	}
	var body strings.Builder
	if err = tpl.Execute(&body, fields{"Direction": direction, "Locale": locale, "Branded": b.Enabled, "Copy": localized, "Values": values, "Details": details}); err != nil {
		return out, err
	}
	out = domain.AccountMail{ID: uuid.NewString(), To: to, Subject: strings.NewReplacer("\r", " ", "\n", " ").Replace(localized["subject"]), HTML: body.String()}
	return out, nil
}

func (c *Console) SendDisabledDocuments(ctx context.Context, to, language string, documents []domain.DisabledDocuments) error {
	if c.Mail == nil {
		return domain.ErrUnavailable
	}
	brand, err := c.mailBrand(ctx)
	if err != nil {
		return err
	}
	msg, err := brand.message("document_clean_notify", language, c.Config.EmailLocales, to, map[string]string{
		"userName": to, "url": strings.TrimRight(c.Config.ConsoleWebURL, "/") + "/datasets",
	}, documents...)
	if err != nil {
		return err
	}
	return c.Mail.Send(ctx, msg.ID, msg.To, msg.Subject, msg.HTML)
}
