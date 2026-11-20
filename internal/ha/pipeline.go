package ha

import (
	"context"
	"fmt"
)

// Assist pipelines (wake word, speech-to-text, agent, voice) through Home Assistant's websocket API:
// assist_pipeline/pipeline/list, create, update and set_preferred. The fields are Home Assistant's own
// (PIPELINE_FIELDS in homeassistant/components/assist_pipeline/pipeline.py); engines are entity ids such as
// stt.faster_whisper, tts.piper and conversation.home_assistant. An empty string is sent as null ("none").

// Pipeline is one Assist pipeline as Home Assistant stores it.
type Pipeline struct {
	ID                   string `json:"id,omitempty"`
	Name                 string `json:"name"`
	Language             string `json:"language"`
	ConversationEngine   string `json:"conversation_engine"`
	ConversationLanguage string `json:"conversation_language"`
	STTEngine            string `json:"stt_engine"`
	STTLanguage          string `json:"stt_language"`
	TTSEngine            string `json:"tts_engine"`
	TTSLanguage          string `json:"tts_language"`
	TTSVoice             string `json:"tts_voice"`
	WakeWordEntity       string `json:"wake_word_entity"`
	WakeWordID           string `json:"wake_word_id"`
	PreferLocalIntents   bool   `json:"prefer_local_intents"`
}

// fields is the pipeline as create and update take it: every field, with null for an empty one.
func (p Pipeline) fields() map[string]any {
	null := func(s string) any {
		if s == "" {
			return nil
		}
		return s
	}
	return map[string]any{
		"name": p.Name, "language": p.Language,
		"conversation_engine": p.ConversationEngine, "conversation_language": p.ConversationLanguage,
		"stt_engine": null(p.STTEngine), "stt_language": null(p.STTLanguage),
		"tts_engine": null(p.TTSEngine), "tts_language": null(p.TTSLanguage), "tts_voice": null(p.TTSVoice),
		"wake_word_entity": null(p.WakeWordEntity), "wake_word_id": null(p.WakeWordID),
		"prefer_local_intents": p.PreferLocalIntents,
	}
}

// same: the settings HEMB sets match (the id is Home Assistant's).
func (p Pipeline) same(q Pipeline) bool {
	p.ID, q.ID = "", ""
	return p == q
}

// pipelineJSON reads Home Assistant's nulls as empty strings.
type pipelineJSON struct {
	ID                   string  `json:"id"`
	Name                 string  `json:"name"`
	Language             string  `json:"language"`
	ConversationEngine   string  `json:"conversation_engine"`
	ConversationLanguage string  `json:"conversation_language"`
	STTEngine            *string `json:"stt_engine"`
	STTLanguage          *string `json:"stt_language"`
	TTSEngine            *string `json:"tts_engine"`
	TTSLanguage          *string `json:"tts_language"`
	TTSVoice             *string `json:"tts_voice"`
	WakeWordEntity       *string `json:"wake_word_entity"`
	WakeWordID           *string `json:"wake_word_id"`
	PreferLocalIntents   bool    `json:"prefer_local_intents"`
}

func (j pipelineJSON) pipeline() Pipeline {
	s := func(p *string) string {
		if p == nil {
			return ""
		}
		return *p
	}
	return Pipeline{ID: j.ID, Name: j.Name, Language: j.Language, ConversationEngine: j.ConversationEngine,
		ConversationLanguage: j.ConversationLanguage, STTEngine: s(j.STTEngine), STTLanguage: s(j.STTLanguage),
		TTSEngine: s(j.TTSEngine), TTSLanguage: s(j.TTSLanguage), TTSVoice: s(j.TTSVoice),
		WakeWordEntity: s(j.WakeWordEntity), WakeWordID: s(j.WakeWordID), PreferLocalIntents: j.PreferLocalIntents}
}

// Pipelines lists the Assist pipelines and which one is preferred.
func (ws *WS) Pipelines(ctx context.Context) ([]Pipeline, string, error) {
	var r struct {
		Pipelines []pipelineJSON `json:"pipelines"`
		Preferred string         `json:"preferred_pipeline"`
	}
	if err := ws.Call(ctx, "assist_pipeline/pipeline/list", nil, &r); err != nil {
		return nil, "", err
	}
	out := make([]Pipeline, 0, len(r.Pipelines))
	for _, p := range r.Pipelines {
		out = append(out, p.pipeline())
	}
	return out, r.Preferred, nil
}

// EnsurePipeline makes Home Assistant have a pipeline named want.Name with these settings, check-first: it
// creates it if missing, updates it if a setting differs, and leaves it alone if it matches. preferred also
// makes it the default pipeline. It returns the pipeline's id and what it did ("" when nothing changed).
func (ws *WS) EnsurePipeline(ctx context.Context, want Pipeline, preferred bool) (id, did string, err error) {
	if want.Name == "" || want.Language == "" || want.ConversationEngine == "" {
		return "", "", fmt.Errorf("a pipeline needs a name, a language and a conversation engine")
	}
	if want.ConversationLanguage == "" {
		want.ConversationLanguage = want.Language
	}
	list, pref, err := ws.Pipelines(ctx)
	if err != nil {
		return "", "", err
	}
	var have *Pipeline
	for i := range list {
		if list[i].Name == want.Name {
			if have != nil {
				return "", "", fmt.Errorf("Home Assistant has two Assist pipelines named %q: rename one so HEMB knows which is its own", want.Name)
			}
			have = &list[i]
		}
	}
	switch {
	case have == nil:
		var made pipelineJSON
		if err := ws.Call(ctx, "assist_pipeline/pipeline/create", want.fields(), &made); err != nil {
			return "", "", err
		}
		id, did = made.ID, "created"
	case !have.same(want):
		f := want.fields()
		f["pipeline_id"] = have.ID
		if err := ws.Call(ctx, "assist_pipeline/pipeline/update", f, nil); err != nil {
			return "", "", err
		}
		id, did = have.ID, "updated"
	default:
		id = have.ID
	}
	if preferred && pref != id {
		if err := ws.Call(ctx, "assist_pipeline/pipeline/set_preferred", map[string]any{"pipeline_id": id}, nil); err != nil {
			return id, did, err
		}
		if did == "" {
			did = "made preferred"
		} else {
			did += " and made preferred"
		}
	}
	return id, did, nil
}

// DeletePipeline removes the pipeline named name, if there is one (for prune). Home Assistant refuses to
// delete the preferred pipeline; that error is returned as it is.
func (ws *WS) DeletePipeline(ctx context.Context, name string) (bool, error) {
	list, _, err := ws.Pipelines(ctx)
	if err != nil {
		return false, err
	}
	for _, p := range list {
		if p.Name == name {
			return true, ws.Call(ctx, "assist_pipeline/pipeline/delete", map[string]any{"pipeline_id": p.ID}, nil)
		}
	}
	return false, nil
}

// RegistryEntity is one entry of Home Assistant's entity registry.
type RegistryEntity struct {
	EntityID      string `json:"entity_id"`
	ConfigEntryID string `json:"config_entry_id"`
	Platform      string `json:"platform"`
	DisabledBy    string `json:"disabled_by"`
}

// Entities is Home Assistant's whole entity registry: which integration (platform) and entry made each entity.
func (ws *WS) Entities(ctx context.Context) ([]RegistryEntity, error) {
	var all []RegistryEntity
	if err := ws.Call(ctx, "config/entity_registry/list", nil, &all); err != nil {
		return nil, err
	}
	return all, nil
}

// EntryEntities lists the entities an integration entry made whose id starts with domain + "." (like "stt"),
// so HEMB can name the engines its Wyoming entries added in a pipeline.
func (ws *WS) EntryEntities(ctx context.Context, entryID, domain string) ([]string, error) {
	all, err := ws.Entities(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range all {
		if e.ConfigEntryID == entryID && e.DisabledBy == "" && len(e.EntityID) > len(domain) && e.EntityID[:len(domain)+1] == domain+"." {
			out = append(out, e.EntityID)
		}
	}
	return out, nil
}
