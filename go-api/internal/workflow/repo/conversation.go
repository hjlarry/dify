package repo

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"
	app "github.com/langgenius/dify/go-api/internal/app/domain"
	"github.com/langgenius/dify/go-api/internal/repo/sqlc"
	"github.com/langgenius/dify/go-api/internal/workflow/domain"
)

// Initialize only missing definitions. The conversation owns its values
// across publications, including variables with non-UUID ids in older DSLs.
func (s Runs) Conversation(ctx context.Context, j domain.Job) (string, error) {
	o := j.Owner
	if o.Conversation == "" {
		return "", nil
	}
	defs, err := app.ParseVariables(j.Definition.Conversation)
	if err != nil {
		return "", err
	}
	var result string
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := sqlc.New(tx)
		_, stopping, err := lockRun(ctx, q, j)
		if err != nil {
			return err
		}
		if stopping {
			return domain.ErrStopped
		}
		if _, err = q.LockRunConversation(ctx, sqlc.LockRunConversationParams{Tenant: o.Tenant, App: o.App, Actor: o.User, ActorRole: o.Role, Conversation: o.Conversation}); err != nil {
			return noRow(err, domain.ErrNoRun)
		}
		for _, v := range defs {
			if v.ID == "" {
				v.ID = domain.VariableID("", v.Name)
			}
			if err = v.Normalize("conversation"); err != nil {
				return err
			}
			b, err := json.Marshal(v)
			if err != nil {
				return err
			}
			err = q.AddRunConversationDefault(ctx, sqlc.AddRunConversationDefaultParams{App: o.App, Conversation: o.Conversation, Variable: domain.VariableID(v.ID, v.Name), Data: string(b)})
			if err != nil {
				return err
			}
		}
		rows, err := q.RunConversationValues(ctx, sqlc.RunConversationValuesParams{App: o.App, Conversation: o.Conversation})
		if err != nil {
			return err
		}
		values := make(app.Variables, 0, len(rows))
		for _, row := range rows {
			var v app.Variable
			d := json.NewDecoder(bytes.NewBufferString(row.Data))
			d.UseNumber()
			if !json.Valid([]byte(row.Data)) || d.Decode(&v) != nil || domain.VariableID(v.ID, v.Name) != row.ID {
				return domain.ErrRunConflict
			}
			if v.ID == "" {
				v.ID = row.ID
			}
			values = append(values, v)
		}
		result, err = values.Serialize()
		return err
	})
	return result, err
}
