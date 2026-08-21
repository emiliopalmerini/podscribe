package providers

import (
	"fmt"

	"github.com/emiliopalmerini/podscribe/internal/apperr"
	"github.com/emiliopalmerini/podscribe/internal/config"
	elclient "github.com/emiliopalmerini/podscribe/internal/elevenlabs"
	"github.com/emiliopalmerini/podscribe/internal/transcription"
)

// New constructs the provider selected by a resolved profile. Provider-specific
// credentials and endpoints meet at this boundary and are never resolved
// independently by command code.
func New(rt config.Runtime) (transcription.Provider, error) {
	switch rt.Provider {
	case config.ProviderElevenLabs:
		return elclient.NewClient(rt.BaseURL, rt.Credential), nil
	default:
		return nil, apperr.New(apperr.CodeConfig, fmt.Sprintf("unsupported provider %q", rt.Provider))
	}
}
