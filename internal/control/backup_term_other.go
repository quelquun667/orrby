//go:build !linux

package control

import "errors"

// readSecretTerminal is Linux's only: elsewhere the passphrase comes from
// its file or ORRBY_BACKUP_PASSPHRASE.
func readSecretTerminal(string) (string, error) {
	return "", errors.New("asking at the terminal works on Linux only: use --passphrase-file")
}
