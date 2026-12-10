package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/control4os"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/internal/scaffold"
	"github.com/driverforge/cli/internal/ui"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
	"github.com/spf13/pflag"
)

type compatibilityFlags struct {
	versions string
	proxies  string
}

func addCompatibilityFlags(flags *pflag.FlagSet, opts *compatibilityFlags) {
	flags.StringVar(&opts.versions, "supported-os", "", "comma-separated Control4 OS releases, e.g. 3.4.2,4.3.2")
	flags.StringVar(&opts.proxies, "proxies", "", "comma-separated driver proxy types, or 'none'")
}

func gatherCompatibility(base driverforgeconfig.Compatibility, authored driverxml.Compatibility, flags compatibilityFlags, prompt bool) (driverforgeconfig.Compatibility, error) {
	versions := base.SupportedOS
	if versions == nil && authored.MinimumOS != "" {
		versions = []string{authored.MinimumOS}
	}
	if flags.versions != "" {
		versions = fieldsCSV(flags.versions)
	} else if prompt && base.SupportedOS == nil {
		answer, err := ui.PromptOptional("Supported Control4 OS releases", "Enter major.minor.patch releases separated by commas. Leave blank to decide later.", strings.Join(versions, ","))
		if err != nil {
			return base, err
		}
		versions = fieldsCSV(answer)
	}

	proxies := base.Proxies
	if proxies == nil {
		proxies = authored.Proxies
	}
	if flags.proxies != "" {
		proxies = fieldsCSV(flags.proxies)
		if flags.proxies == "none" {
			proxies = []string{}
		}
	} else if prompt && base.Proxies == nil {
		answer, err := ui.PromptOptional("Target Control4 proxy types", "Enter proxy types separated by commas. Leave blank for a driver without proxies.", strings.Join(proxies, ","))
		if err != nil {
			return base, err
		}
		proxies = fieldsCSV(answer)
		if proxies == nil {
			proxies = []string{}
		}
	}
	compat := driverforgeconfig.Compatibility{SupportedOS: versions, Proxies: proxies}
	if err := validateCompatibility(compat); err != nil {
		return base, clierr.WithCode(clierr.Wrap(err, "invalid driver compatibility", "use --supported-os with major.minor.patch releases and --proxies with proxy types"), codeInvalidConfig)
	}
	return compat, nil
}

var proxyName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

func validateCompatibility(compat driverforgeconfig.Compatibility) error {
	if _, err := control4os.Oldest(compat.SupportedOS); err != nil {
		return err
	}
	for _, proxy := range compat.Proxies {
		if !proxyName.MatchString(proxy) {
			return fmt.Errorf("%q isn't a valid proxy type", proxy)
		}
	}
	return nil
}

func fieldsCSV(value string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	items := strings.Split(value, ",")
	for i := range items {
		items[i] = strings.TrimSpace(items[i])
	}
	return items
}

func initCompatibility(srcDir string, cfg *driverforgeconfig.Config, flags compatibilityFlags, fresh bool) (driverforgeconfig.Compatibility, error) {
	var base driverforgeconfig.Compatibility
	if cfg != nil {
		base = cfg.Compatibility
	}
	xml, err := os.ReadFile(filepath.Join(srcDir, "driver.xml"))
	if err != nil {
		return base, err
	}
	authored, err := readAuthoredCompatibility(xml)
	if err != nil {
		return base, err
	}
	return gatherCompatibility(base, authored, flags, !fresh && !structured() && ui.Interactive(flagNoTUI))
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
