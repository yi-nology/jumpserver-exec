package handler

import (
	"fmt"
	"strings"
)

// hasControlChar reports whether a value carries a character that could be
// interpreted as terminal input (CR/LF/ESC/C0 or DEL). The koko TUI is driven
// by typing into a PTY: a newline or escape sequence inside an asset name
// would inject extra keystrokes instead of selecting that asset.
func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// checkNoControlChars refuses control characters in a tool field.
func checkNoControlChars(field, value string) error {
	if hasControlChar(value) {
		return fmt.Errorf("%s must not contain control characters (CR/LF/ESC etc.)", field)
	}
	return nil
}

// checkAssetArg validates a single-asset tool's asset argument: non-empty and
// free of control characters. An empty asset used to reach the TUI search box
// empty and log into the first asset in koko's list.
func checkAssetArg(asset string) error {
	if strings.TrimSpace(asset) == "" {
		return fmt.Errorf("asset is required")
	}
	return checkNoControlChars("asset", asset)
}

// checkAccountArg validates an optional account without requiring it.
func checkAccountArg(account string) error {
	return checkNoControlChars("account", account)
}

// checkAssetsList rejects control characters in any asset of a multi-host
// sweep. Blank names are left to the sweep's SkipBlank option.
func checkAssetsList(assets []string) error {
	for _, a := range assets {
		if err := checkNoControlChars("asset", a); err != nil {
			return err
		}
	}
	return nil
}
