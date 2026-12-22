package hwlab

import (
	"regexp"
	"strconv"
	"strings"
)

// The initrd prompt is the one place a hidden or slow unlock shows up: the
// prompt line itself ends without a newline, and a timeout turns into
// emergency mode with no obvious marker. This parser reads a captured serial
// transcript and records the timing, so a run says "prompt at 3.1s, unlocked
// at 25s, 2 attempts" or "timed out at 122s, emergency mode" rather than
// just "it hung".

// stampPattern matches a kernel-style timestamp at the start of a line:
// "[   14.201117]".
var stampPattern = regexp.MustCompile(`(?m)^\[\s*(\d+\.\d+)\]`)

// PromptRecord is what the initrd prompt did; it is the record's prompt
// field. Devices is the LUKS device the prompt was for.
type PromptRecord struct {
	Device        string  `json:"device"`
	PromptSeen    bool    `json:"promptSeen"`
	AppearedAfter float64 `json:"appearedAfterSeconds,omitempty"`
	UnlockedAfter float64 `json:"unlockedAfterSeconds,omitempty"`
	TimeoutAfter  float64 `json:"timeoutAfterSeconds,omitempty"`
	Attempts      int     `json:"attempts,omitempty"` // wrong-then-right is 2
	Outcome       string  `json:"outcome"`            // "unlocked", "timeout", "unknown"
	Note          string  `json:"note,omitempty"`
}

// ParsePromptLog reads transcript for device's prompt. It only counts lines
// that name the device, so vault's prompt never lands in cryptroot's record.
func ParsePromptLog(transcript, device string) PromptRecord {
	rec := PromptRecord{Device: device, Outcome: "unknown"}
	lines := strings.Split(transcript, "\n")
	inDevice := false
	for _, line := range lines {
		stamp := lineStamp(line)
		switch {
		case strings.Contains(line, "Cryptography Setup for "+device):
			inDevice = true
		case strings.Contains(line, "Cryptography Setup for ") && inDevice:
			// Another device's setup starts: this one's section ends.
			inDevice = false
		}
		if !inDevice {
			continue
		}
		switch {
		case strings.Contains(line, "Please enter passphrase") || strings.Contains(line, "Enter passphrase"):
			rec.Attempts++
			if !rec.PromptSeen {
				rec.PromptSeen = true
				rec.AppearedAfter = stamp
			}
			if rec.TimeoutAfter == 0 && strings.Contains(line, "try again") {
				// "Passphrase incorrect, please try again:" is the retry.
			}
		case strings.Contains(line, "Passphrase incorrect") || strings.Contains(line, "try again"):
			// The retry line itself is not a prompt; the next prompt is.
		case strings.Contains(line, "Finished Cryptography Setup for "+device):
			rec.Outcome = "unlocked"
			rec.UnlockedAfter = stamp
		case strings.Contains(line, "Timed out waiting for passphrase") || strings.Contains(line, "Timed out"):
			rec.Outcome = "timeout"
			rec.TimeoutAfter = stamp
		case strings.Contains(line, "Welcome to emergency mode"):
			rec.Note = "emergency mode"
		}
	}
	if rec.Outcome == "unknown" && rec.PromptSeen {
		// The prompt appeared but neither unlocked nor timed out in the
		// capture: a hang, or a capture cut short.
		rec.Note = strings.TrimSpace(rec.Note + " no unlock or timeout seen")
	}
	return rec
}

// lineStamp is the leading timestamp of a line, or 0.
func lineStamp(line string) float64 {
	m := stampPattern.FindStringSubmatch(line)
	if m == nil {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	return v
}
