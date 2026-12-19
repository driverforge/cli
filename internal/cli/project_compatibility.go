package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/control4os"
	"github.com/driverforge/cli/internal/scaffold"
	"github.com/driverforge/cli/internal/ui"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
	"github.com/spf13/pflag"
)

// What a driver works with is declared in driver.xml, the only place Control4
// reads it from: the oldest Control4 OS it runs on, as <minimum_os_version>,
// and its proxies, as <proxies>.

type compatibilityFlags struct {
	minimumOS string
}

func addCompatibilityFlags(flags *pflag.FlagSet, opts *compatibilityFlags) {
	flags.StringVar(&opts.minimumOS, "minimum-os", "", "oldest Control4 OS release the driver runs on, e.g. 3.3.0, written to driver.xml")
}

// gatherMinimumOS settles the driver's minimum Control4 OS: the flag, then
// what driver.xml already declares, then a prompt. "" leaves it undeclared.
func gatherMinimumOS(authored driverxml.Compatibility, flags compatibilityFlags, prompt bool) (string, error) {
	minimum := authored.MinimumOS
	if flags.minimumOS != "" {
		minimum = strings.TrimSpace(flags.minimumOS)
	} else if prompt && authored.MinimumOS == "" {
		answer, err := ui.PromptOptional("Minimum Control4 OS", "The oldest Control4 OS release the driver runs on, e.g. 3.3.0. It is written to driver.xml as <minimum_os_version>. Leave blank to decide later.", "")
		if err != nil {
			return "", err
		}
		minimum = strings.TrimSpace(answer)
	}
	if minimum != "" {
		if _, err := control4os.Parse(minimum); err != nil {
			return "", clierr.WithCode(clierr.Wrap(err, "invalid minimum Control4 OS", "use --minimum-os with a major.minor.patch release, e.g. 3.3.0"), codeInvalidConfig)
		}
	}
	return minimum, nil
}

// withMinimumOS sets driver.xml's <minimum_os_version>, reporting whether it
// changed. An empty minimum leaves the file as it is.
func withMinimumOS(xml []byte, minimum string) ([]byte, bool, error) {
	if minimum == "" {
		return xml, false, nil
	}
	authored, err := readAuthoredCompatibility(xml)
	if err != nil {
		return nil, false, err
	}
	if authored.MinimumOS == minimum {
		return xml, false, nil
	}
	updated, err := driverxml.WriteMinimumOS(xml, minimum)
	if err != nil {
		return nil, false, clierr.WithCode(clierr.Wrap(err, "couldn't set driver.xml's minimum OS", "check the root devicedata element and XML syntax"), codeInvalidConfig)
	}
	return updated, true, nil
}

func initMinimumOS(srcDir string, flags compatibilityFlags, fresh bool) (string, error) {
	xml, err := os.ReadFile(filepath.Join(srcDir, "driver.xml"))
	if err != nil {
		return "", err
	}
	authored, err := readAuthoredCompatibility(xml)
	if err != nil {
		return "", err
	}
	return gatherMinimumOS(authored, flags, !fresh && !structured() && ui.Interactive(flagNoTUI))
}

func readAuthoredCompatibility(xml []byte) (driverxml.Compatibility, error) {
	if xml == nil {
		return driverxml.Compatibility{}, nil
	}
	authored, err := driverxml.ReadCompatibility(xml)
	if err != nil {
		return authored, clierr.WithCode(clierr.Wrap(err, "invalid driver.xml", "check the root devicedata element and XML syntax"), codeInvalidConfig)
	}
	slices.Sort(authored.Proxies)
	authored.Proxies = slices.Compact(authored.Proxies)
	return authored, nil
}

func renderedCompatibility(files []scaffold.File) (driverxml.Compatibility, error) {
	for _, path := range []string{"src/driver.xml", "driver.xml"} {
		for _, file := range files {
			if file.Path == path {
				return readAuthoredCompatibility(file.Data)
			}
		}
	}
	return driverxml.Compatibility{}, nil
}
