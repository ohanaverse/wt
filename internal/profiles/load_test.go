package profiles

import "os"

// Load reads profiles.toml. A missing file is not an error: it returns
// Store{Enabled: true} (profiles on, none defined yet), matching
// config.Load's "empty Config if config.toml does not exist" convention.
func Load() (Store, error) {
	data, err := os.ReadFile(Path())
	if os.IsNotExist(err) {
		return Store{Enabled: true}, nil
	}
	if err != nil {
		return Store{}, err
	}
	return ParseStore(data)
}

// LoadSlots reads SlotPath(). A missing file is not an error: it is an
// empty store, so a machine with no slot profiles shows no profile rows.
func LoadSlots() (SlotStore, error) {
	data, err := os.ReadFile(SlotPath())
	if os.IsNotExist(err) {
		return SlotStore{}, nil
	}
	if err != nil {
		return SlotStore{}, err
	}
	return ParseSlots(data)
}
