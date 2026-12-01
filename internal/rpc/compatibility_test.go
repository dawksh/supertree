package rpc

import (
	"errors"
	"strings"
	"testing"

	"github.com/dawksh/supertree/internal/command"
)

func TestNativeClientRequiresNegotiatedControlSchemaAndCapabilities(t *testing.T) {
	capabilities := []string{"native-workspace-metadata", "native-buffer-layouts-v1", "native-terminal-intents-v1", "native-panes-v1", "native-workspace-client-v1"}
	valid := Status{SchemaVersion: command.SchemaVersion, Capabilities: capabilities}
	if err := CheckNativeClient(valid); err != nil {
		t.Fatal(err)
	}
	for _, version := range []int{0, command.SchemaVersion + 1} {
		s := valid
		s.SchemaVersion = version
		var coded *command.Error
		if err := CheckNativeClient(s); !errors.As(err, &coded) || coded.Code != "protocol_mismatch" {
			t.Fatal("accepted incompatible schema", err)
		}
	}
	for i := range capabilities {
		s := valid
		s.Capabilities = append(append([]string{}, capabilities[:i]...), capabilities[i+1:]...)
		if err := CheckNativeClient(s); err == nil || !strings.Contains(err.Error(), capabilities[i]) || !strings.Contains(err.Error(), "preserving") {
			t.Fatal("missing capability did not preserve loaded host", err)
		}
	}
}
