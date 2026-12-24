package secrets

import "errors"

const keychainName = CredentialManager

// checkPrivate accepts no token file on Windows, where a file's mode says nothing about who may open
// it: the token is kept in Windows Credential Manager (config.md §2, D-427).
func checkPrivate(string, string) error { return errors.ErrUnsupported }
