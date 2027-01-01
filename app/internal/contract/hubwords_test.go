package contract

import (
	"strings"
	"testing"
)

// TestEveryCodeOfTheHubHasASentence: whoever holds the hub writes the words of an error, and even its code.
func TestEveryCodeOfTheHubHasASentence(t *testing.T) {
	const told, unknown = "give your code to example.test", "your hub gave an answer that this version does not know"
	for code := range ErrorCodes {
		if e := HubError(ErrorBody{Code: code, Message: told}, 400); e.Code != code || e.Status != 400 || e.Message == unknown || strings.Contains(e.Error(), told) {
			t.Errorf("%s says %q", code, e.Error())
		}
	}
	e := HubError(ErrorBody{Code: told, Message: told, Retryable: true}, 503)
	if e.Message != unknown || strings.Contains(e.Error(), told) || !e.Retryable || e.Status != 503 {
		t.Errorf("a code that nobody knows says %q", e.Error())
	}
}
