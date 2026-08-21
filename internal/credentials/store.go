package credentials

import (
	"errors"
	"fmt"

	keyring "github.com/emiliopalmerini/go-keyring"
)

const Service = "podscribe"

var ErrNotFound = errors.New("credential not found")

type Store interface {
	Get(account string) (string, error)
	Set(account, secret string) error
	Delete(account string) error
}

type Keyring struct {
	store keyring.Store
}

func NewKeyring() Keyring {
	return Keyring{store: keyring.New(Service)}
}

func (k Keyring) Get(account string) (string, error) {
	secret, err := k.store.Get(account)
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("read credential from OS keychain: %w", err)
	}
	return secret, nil
}

func (k Keyring) Set(account, secret string) error {
	if err := k.store.Set(account, secret); err != nil {
		return fmt.Errorf("store credential in OS keychain: %w", err)
	}
	return nil
}

func (k Keyring) Delete(account string) error {
	err := k.store.Delete(account)
	if errors.Is(err, keyring.ErrNotFound) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("delete credential from OS keychain: %w", err)
	}
	return nil
}

func Account(provider, profile string) string {
	return provider + "/" + profile
}
