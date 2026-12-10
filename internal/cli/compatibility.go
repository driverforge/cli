package cli

import (
	"fmt"

	"github.com/driverforge/cli/internal/clierr"
	"github.com/driverforge/cli/internal/control4os"
	"github.com/driverforge/cli/internal/driverforgeconfig"
	"github.com/driverforge/cli/pkg/c4z/driverxml"
)

type deployPolicy struct {
	refresh bool
	force   bool
}

func projectMinimumOS(cfg *driverforgeconfig.Config) (string, error) {
	if cfg == nil {
		return "", nil
	}
	minimum, err := control4os.Oldest(cfg.SupportedOS)
	if err != nil {
		return "", clierr.WithCode(clierr.Wrap(err, "invalid supportedOs in .driverforge/config.json", "use a list of major.minor.patch OS releases"), codeInvalidConfig)
	}
	return minimum, nil
}

func checkDeployMinimumOS(archive, controllerOS string, force bool) error {
	if force {
		return nil
	}
	xml, err := readC4zEntry(archive, "driver.xml")
	if err != nil {
		return err
	}
	compat, err := driverxml.ReadCompatibility(xml)
	if err != nil {
		return clierr.WithCode(clierr.Wrap(err, "couldn't read the driver's OS minimum", "check the packaged driver.xml"), codeDeployFailed)
	}
	if compat.MinimumOS == "" {
		return nil
	}
	required, err := control4os.Parse(compat.MinimumOS)
	if err != nil {
		return clierr.WithCode(clierr.Wrap(err, "invalid minimum_os_version in the driver", "correct the version or pass --force to deploy for testing"), codeDeployFailed)
	}
	running, err := control4os.ParseController(controllerOS)
	if err != nil {
		return clierr.WithCode(clierr.User(
			fmt.Sprintf("the controller did not report an OS release that can be checked against %s", required),
			"check the controller's OS or pass --force to deploy for testing"), codeDeployFailed)
	}
	if running.Compare(required) < 0 {
		return clierr.WithCode(clierr.User(
			fmt.Sprintf("this driver requires Control4 OS %s or newer; the controller runs %s", required, running),
			"select a compatible controller or pass --force to deploy for testing"), codeDeployFailed)
	}
	return nil
}
