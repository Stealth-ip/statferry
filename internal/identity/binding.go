package identity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"statferry/internal/profile"
)

const projectionVersion = 2

var ErrProjectionBound = errors.New("identity state is bound to a different source or projection")

// Binding is the logical owner of a versioned projection state directory.
// It records operator-chosen stable identifiers, never acquisition data.
type Binding struct {
	SourceKind   string `json:"source_kind"`
	SourceID     string `json:"source_id"`
	ProjectionID string `json:"projection_id"`
}

func (b Binding) Valid() bool {
	return validID(b.SourceKind) && validID(b.SourceID) && validID(b.ProjectionID)
}

func validID(id string) bool {
	return len(id) > 0 && len(id) <= 63 && id[0] != '-' && id[len(id)-1] != '-' &&
		!strings.ContainsFunc(id, func(r rune) bool {
			return r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9')
		})
}

// OpenProjection locks a dedicated state directory and only creates new
// identity state when no record exists. It never converts a v1 record.
func OpenProjection(dir, informURL, model, explicitMAC string, binding Binding) (*Store, error) {
	if err := validateProjectionRequest(model, explicitMAC, binding); err != nil {
		return nil, err
	}
	return open(dir, informURL, model, explicitMAC, binding)
}

// CheckProjection reads existing state without locking or creating a
// record. This cannot prove a later writer will obtain the lock.
func CheckProjection(dir, informURL, model, explicitMAC string, binding Binding) error {
	if err := validateProjectionRequest(model, explicitMAC, binding); err != nil {
		return err
	}
	record, err := readRecord(filepath.Join(dir, recordName), explicitMAC != "")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return matchRecord(record, informURL, model, explicitMAC, binding)
}

func validateProjectionRequest(model, explicitMAC string, binding Binding) error {
	if _, known := profile.Lookup(model); !known || !binding.Valid() ||
		explicitMAC != "" && (model != CompanionModel || !ValidCompanionMAC(explicitMAC)) {
		return ErrInvalid
	}
	return nil
}

func matchRecord(record Record, informURL, model, explicitMAC string, binding Binding) error {
	wantVersion := version
	if binding != (Binding{}) {
		wantVersion = projectionVersion
	}
	if record.Version != wantVersion || record.Model != model {
		return ErrInvalid
	}
	if record.InformURL != informURL {
		return ErrBound
	}
	if record.Binding != binding {
		return ErrProjectionBound
	}
	if explicitMAC != "" && record.MAC != explicitMAC {
		return errors.New("companion.mac does not match the saved Flex identity")
	}
	return nil
}
