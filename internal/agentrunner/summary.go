package agentrunner

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"ks-agent/internal/apperr"
	"ks-agent/internal/media"
	"ks-agent/internal/model"
	"ks-agent/internal/store"
)

const chatSummarySystemPrompt = `You maintain a rolling handoff summary for a coding agent conversation.

Merge the previous summary with the new transcript. Keep facts that are still true, update anything that changed, and drop details that are no longer useful.

Return the summary in exactly this format:

## Objective
One or two sentences describing the current goal.

## Important Details
- Constraints, decisions, commands, paths, versions, credentials names, errors and user preferences that matter.

## Work State
### Completed
- Finished work, with verification that was run.

### Active
- Work currently in progress and the exact point reached.

### Blocked
- Current blockers, or "- None".

## Next Move
1. The immediate next concrete actions.

## Relevant Files
- Exact file paths and what they contain or need.

Rules:
- Preserve exact file paths, commands, identifiers and error messages.
- Do not invent facts. If something is unknown, say so.
- Do not include code blocks or long logs.
- Keep the summary concise: aim for 300-800 words.`

const (
	summaryMaxTranscriptChars = 120000
	summaryMinTranscriptChars = 8000
	summaryMaxMessageChars    = 8000
	summaryMaxSavedChars      = 50000
)

func formatSummaryMessage(message model.Message) string {
	parts := make([]string, 0, 2+len(message.ToolCalls))
	switch message.Role {
	case "assistant":
		if strings.TrimSpace(message.Content) != "" {
			parts = append(parts, message.Content)
		}
		for _, call := range message.ToolCalls {
			parts = append(parts, fmt.Sprintf("tool call %s: %s", call.Function.Name, call.Function.Arguments))
		}
	case "tool":
		suffix := ""
		if message.ToolCallID != nil && *message.ToolCallID != "" {
			suffix = fmt.Sprintf(" (%s)", *message.ToolCallID)
		}
		parts = append(parts, fmt.Sprintf("tool result%s: %s", suffix, media.StripMarkers(message.Content)))
	default:
		if strings.TrimSpace(message.Content) != "" {
			parts = append(parts, message.Content)
		}
	}
	joined := strings.Join(parts, "\n")
	if joined == "" {
		joined = "(empty)"
	}
	text := joined
	if utf8.RuneCountInString(text) > summaryMaxMessageChars {
		text = string([]rune(text)[:summaryMaxMessageChars]) + "\n[...truncated]"
	}
	return fmt.Sprintf("%s: %s", strings.ToUpper(message.Role), text)
}

func buildSummaryTranscript(messages []model.Message, maxChars int) string {
	if maxChars <= 0 {
		maxChars = summaryMaxTranscriptChars
	}
	selected := make([]string, 0, len(messages))
	used := 0
	truncated := false
	for i := len(messages) - 1; i >= 0; i-- {
		line := formatSummaryMessage(messages[i])
		if used+len(line) > maxChars {
			if len(selected) == 0 {
				runes := []rune(line)
				if len(runes) > maxChars {
					runes = runes[:maxChars]
				}
				selected = append(selected, string(runes)+"\n[...truncated]")
			} else {
				truncated = true
			}
			break
		}
		selected = append(selected, line)
		used += len(line) + 2
	}
	lines := make([]string, 0, len(selected))
	for i := len(selected) - 1; i >= 0; i-- {
		lines = append(lines, selected[i])
	}
	transcript := strings.Join(lines, "\n\n")
	if truncated {
		transcript = "[...earlier transcript truncated...]\n\n" + transcript
	}
	return transcript
}

func buildSummaryPrompt(previous, transcript string) string {
	previous = strings.TrimSpace(previous)
	if previous == "" {
		previous = "(none)"
	}
	if strings.TrimSpace(transcript) == "" {
		transcript = "(empty)"
	}
	return fmt.Sprintf(
		"## Previous summary\n%s\n\n## New transcript to merge\n%s\n\nUpdate the summary using the required format. Keep facts from the previous summary that remain relevant, update the work state, and add facts from the new transcript.",
		previous,
		transcript,
	)
}

// SummarizeChat asks the configured model for a fresh handoff summary of the
// chat and saves it with the latest message as the covered boundary.
func (m *Manager) SummarizeChat(
	ctx context.Context,
	chat model.Chat,
	project model.Project,
	modelID string,
	providerOverride *model.Provider,
	modelOverride *model.ModelEntry,
) (*model.ChatSummary, error) {
	if m.Active(chat.ID) {
		return nil, apperr.Conflict("AI is running on this chat. Stop it before generating a summary.")
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" && chat.ModelID != nil {
		modelID = strings.TrimSpace(*chat.ModelID)
	}
	if modelID == "" {
		return nil, apperr.BadRequest("modelId is required (add a provider and model first)")
	}
	var mdl *model.ModelEntry
	if providerOverride != nil || modelOverride != nil {
		if providerOverride == nil || modelOverride == nil {
			return nil, apperr.BadRequest("both a model and a provider override are required")
		}
		mdl = modelOverride
	} else {
		fetched, err := m.store.GetModel(modelID)
		if err != nil {
			return nil, err
		}
		mdl = fetched
	}

	messages, err := m.store.ListMessages(chat.ID)
	if err != nil {
		return nil, err
	}
	if len(messages) == 0 {
		return nil, apperr.BadRequest("this chat has no messages to summarize")
	}
	budgetChars := summaryMaxTranscriptChars
	if mdl.ContextWindow > 0 {
		budgetChars = int(float64(mdl.ContextWindow*4) * 0.5)
		if budgetChars < summaryMinTranscriptChars {
			budgetChars = summaryMinTranscriptChars
		}
		if budgetChars > summaryMaxTranscriptChars {
			budgetChars = summaryMaxTranscriptChars
		}
	}
	previous := ""
	if existing, err := m.store.GetChatSummary(chat.ID); err == nil && existing != nil {
		previous = existing.Summary
	}
	transcript := buildSummaryTranscript(messages, budgetChars)
	user := buildSummaryPrompt(previous, transcript)
	text, err := m.CompleteWithOverride(ctx, project, modelID, chatSummarySystemPrompt, user, providerOverride, modelOverride)
	if err != nil {
		return nil, err
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, apperr.New(502, "summary response was empty")
	}
	if utf8.RuneCountInString(text) > summaryMaxSavedChars {
		text = string([]rune(text)[:summaryMaxSavedChars])
	}
	if m.Active(chat.ID) {
		return nil, apperr.Conflict("AI is running on this chat. Stop it before generating a summary.")
	}
	saved := model.ChatSummary{
		ChatID:           chat.ID,
		Summary:          text,
		CoveredMessageID: messages[len(messages)-1].ID,
		UpdatedAt:        store.Now(),
	}
	if err := m.store.SaveChatSummary(saved); err != nil {
		return nil, err
	}
	return &saved, nil
}
