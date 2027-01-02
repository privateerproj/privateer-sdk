package waiver

import (
	"fmt"

	"github.com/goccy/go-yaml"

	"github.com/privateerproj/privateer-sdk/utils"
)

// header is written at the top of a saved file.
const header = "# Accepted findings. Each one needs a reason and ends on a date.\n# Review changes to this file like code.\n"

// Save writes the file to path, replacing it atomically. It refuses to write a
// file that Load would refuse. Comments added by hand are not kept.
func (f File) Save(path string) error {
	f.Version = fileVersion
	if err := f.Validate(); err != nil {
		return fmt.Errorf("not saving %s: %w", path, err)
	}
	data, err := yaml.MarshalWithOptions(f, yaml.IndentSequence(true))
	if err != nil {
		return fmt.Errorf("encoding waivers: %w", err)
	}
	if err := utils.WriteFileAtomic(path, append([]byte(header), data...), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", path, err)
	}
	return nil
}
