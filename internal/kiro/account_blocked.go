package kiro

import "time"

const (
	// blockedNote is shown as the credential note in the management panel,
	// the only free-text field CPA reads back from a plugin auth file.
	blockedNote = "Kiro rejected this account (HTTP 403: User is not authorized). The account may be blocked. Re-enable it manually after access is restored."
	// Recognize notes saved by older versions so recovery still clears them.
	legacyBlockedNote = "Kiro 拒绝了该账号（HTTP 403 User is not authorized），可能已被封禁；确认解封后请手动启用"
	blockedAtKey      = "kiro4cpa_blocked_at"
)

// markAccountBlocked disables the credential and records why. A note the user
// wrote is kept; the reason then only appears in the plugin log.
func markAccountBlocked(fields, metadata map[string]any, now time.Time) (map[string]any, map[string]any) {
	fields = cloneMap(fields)
	fields["disabled"] = true
	fields[blockedAtKey] = now.UTC().Format(time.RFC3339)
	metadata["disabled"] = true
	if note, _ := fields["note"].(string); note == "" || note == blockedNote || note == legacyBlockedNote {
		fields["note"] = blockedNote
		metadata["note"] = blockedNote
	}
	return fields, metadata
}

func blockedNoteSet(fields map[string]any) bool {
	_, ok := fields[blockedAtKey]
	return ok
}

// Persist a marker alongside the generated note so a later successful token
// refresh can remove it without deleting edits made in the panel.
const reauthNoteKey = "kiro4cpa_reauth_language"

func reauthNote(language string) string {
	switch language {
	case "en":
		return "Kiro sign-in expired. Authorize this account again from the OAuth login page."
	case "zh-TW":
		return "Kiro 授權已失效，請在「登入授權」頁面重新授權此帳號。"
	default:
		return "Kiro 授权已失效，请在「登录授权」页面重新授权此账号。"
	}
}

func markReauthRequired(fields, metadata map[string]any, language string) {
	fields["disabled"], metadata["disabled"] = true, true
	clearReauthNote(fields, metadata)
	note, _ := fields["note"].(string)
	if note == "" {
		note = reauthNote(language)
		fields[reauthNoteKey] = language
		fields["note"] = note
	}
	metadata["note"] = note
}

func clearReauthNote(fields, metadata map[string]any) {
	language, ok := fields[reauthNoteKey].(string)
	if !ok {
		return
	}
	delete(fields, reauthNoteKey)
	delete(metadata, reauthNoteKey)
	if fields["note"] == reauthNote(language) {
		fields["note"] = ""
		if metadata != nil {
			metadata["note"] = ""
		}
	}
}
