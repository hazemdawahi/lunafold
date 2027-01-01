package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hazemdawahi/lunafold/app/internal/contract"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/control"
	"github.com/hazemdawahi/lunafold/app/internal/runtime/secrets"
)

// The end-to-end harness's switches (docs/integration/harness.md N1, N2); honoured only with
// LUNAFOLD_TEST_HOOKS=1.
const (
	envTestSecretsDir = "LUNAFOLD_TEST_SECRETS_DIR"
	envTestCAFile     = "LUNAFOLD_TEST_CA_FILE"
	// envTestLists wakes the lists of a server's projects, which sleep (contract.ServerProjectLists).
	envTestLists = "LUNAFOLD_TEST_SERVER_LISTS"
)

// testHooks returns the secret store and the router HTTP client of this process: with
// LUNAFOLD_TEST_HOOKS=1 the secrets live in LUNAFOLD_TEST_SECRETS_DIR (never the login Keychain)
// and LUNAFOLD_TEST_CA_FILE's certificates are trusted; otherwise both variables are ignored with a
// warning and keychain is the store (a nil client is the default one). A command that reads no
// secret (secretFree: such as the runner, whose token comes from its environment and LUNAFOLD_DATA) may run
// without the directory; its store then refuses every access.
func testHooks(environ []string, stderr io.Writer, keychain contract.SecretStore, secretFree bool) (contract.SecretStore, *http.Client, error) {
	env := map[string]string{}
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	if env[control.TestHooksEnv] != "1" {
		for _, k := range []string{envTestSecretsDir, envTestCAFile, envTestLists} {
			if env[k] != "" {
				fmt.Fprintf(stderr, "lunafold: warning: %s is ignored without %s=1\n", k, control.TestHooksEnv)
			}
		}
		return keychain, nil, nil
	}
	contract.ServerProjectLists = env[envTestLists] == "1"
	contract.IgnoredAgentFiles = contract.SleepingIn(environ).Awake(contract.FeatureAgentState)
	dir := env[envTestSecretsDir]
	var store contract.SecretStore = secrets.FileStore{Dir: dir}
	switch {
	case dir == "" && secretFree:
		store = noSecrets{}
	case !filepath.IsAbs(dir):
		return nil, nil, fmt.Errorf("%s=1 needs %s set to an absolute directory", control.TestHooksEnv, envTestSecretsDir)
	}
	ca := env[envTestCAFile]
	if ca == "" {
		return store, nil, nil
	}
	client, err := trustingClient(ca)
	return store, client, err
}

// secretFreeCommand tells whether the command line reads no secret store: the runner, `lunafold agent`, which signs
// the agent in next to it, and `lunafold at-home`, which setup runs before there is one.
func secretFreeCommand(args []string) bool {
	return len(args) > 0 && slices.Contains([]string{"runner", "agent", "copies", "jobs", "mcp", "at-home"}, args[0])
}

var errNoSecrets = errors.New("secrets: this command has no secret store under " + control.TestHooksEnv + "=1")

// noSecrets is the store of a secret-free command under test hooks: never the login Keychain.
type noSecrets struct{}

func (noSecrets) Get(context.Context, contract.KeychainAccount) (string, error) {
	return "", errNoSecrets
}

func (noSecrets) Set(context.Context, contract.KeychainAccount, string) error { return errNoSecrets }

func (noSecrets) Delete(context.Context, contract.KeychainAccount) error { return errNoSecrets }

// trustingClient trusts the system roots plus every certificate in the PEM file.
func trustingClient(file string) (*http.Client, error) {
	if !filepath.IsAbs(file) {
		return nil, fmt.Errorf("%s must be an absolute path", envTestCAFile)
	}
	pem, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", envTestCAFile, err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("%s holds no certificate", envTestCAFile)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return &http.Client{Transport: tr}, nil
}
