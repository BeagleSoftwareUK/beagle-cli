//go:build integration

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"testing"
)

// Read-only commands against a real server, using the session already stored
// by `beagle login`. Nothing is written.
//
//	BEAGLE_HOST=https://beta.beaglecrm.uk go test -tags integration -run Integration ./internal/cli
func TestIntegrationReads(t *testing.T) {
	if os.Getenv("BEAGLE_HOST") == "" {
		t.Skip("set BEAGLE_HOST to the server to test against")
	}
	for _, args := range [][]string{
		{"whoami"}, {"org", "list"}, {"customers", "list", "--page-size", "2"},
		{"contacts", "list", "--page-size", "2"}, {"projects", "list", "--page-size", "2"},
		{"tasks", "list", "--page-size", "2"}, {"time", "list", "--limit", "2"}, {"search", "test"},
	} {
		var out, errOut bytes.Buffer
		code := Run(context.Background(), append(args, "--json"), &out, &errOut)
		if code != ExitOK {
			t.Errorf("%v: exit %d: %s", args, code, errOut.String())
			continue
		}
		if !json.Valid(out.Bytes()) {
			t.Errorf("%v: the output is not JSON: %s", args, out.String())
		}
	}
}
