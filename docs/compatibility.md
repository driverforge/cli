# Driver compatibility

A driver declares what it works with in `driver.xml`, the only place Control4
reads it from:

- **The oldest Control4 OS it runs on**, as `<minimum_os_version>`. It is a
  floor: the driver claims every release from that one on. Control4 has no way
  to declare a ceiling.
- **Its proxy types**, as `<proxies>`.

```xml
<devicedata>
  <minimum_os_version>3.3.0</minimum_os_version>
  <proxies qty="1">
    <proxy proxybindingid="5001" name="Light">light_v2</proxy>
  </proxies>
  ...
</devicedata>
```

`driverforge new` and `driverforge init` ask for the minimum when the template
or driver doesn't already declare one, and write it to `driver.xml`. In
scripts, pass `--minimum-os 3.3.0`. Template authors declare both in the
template's `driver.xml`.

Every `driverforge build` checks the Lua's API calls against the minimum;
`driverforge build --dry-run` runs the checks without writing an artifact.
Without a minimum, the OS check is skipped.

The embedded Driverforge SDK makes DriverWorks calls of its own, so the oldest
OS a driver can run on is the newer of its minimum and the OS the SDK needs.
When the minimum is older, the OS check warns `minimum_os_below_sdk` once, on
`driver.xml`, naming the version to raise it to, and checks the driver's own
calls against the SDK's version. The SDK's calls aren't reported one by one.

Calls requiring a newer release are warned about as `api_requires_newer_os`,
with their source locations and documented versions. They are warnings, not
errors: the call fails only on controllers older than it. Protect
optional APIs with a runtime feature check such as
`if C4.GetDriverConfigInfoById then`, or add a
`-- driverforge:ignore-os C4:GetDriverConfigInfoById` comment after verifying
compatibility on the target controller (see
[Ignoring findings](checks.md#ignoring-findings)). Calls whose versions are
unknown are listed together in one `os_version_unknown` warning.

Code listed in `checks.exclude` is read like the SDK: its calls aren't
reported one by one. If it needs a newer OS than the minimum, the OS check warns
once, with `minimum_os_below_excluded`. Static analysis covers direct calls with statically
named C4 members, including bracket notation with a string key.

`driverforge build` packages `driver.xml` with the minimum as authored. Composer
refuses to add or update a driver whose minimum is newer than the controller.
Director can still load it. `driverforge deploy` checks the controller's reported
OS before uploading and supports `--force` for deliberate testing.

The XML element is an undocumented Control4 compatibility declaration.
Driver code can read it with `C4:GetDriverConfigInfo("minimum_os_version")`
after initialization. The API accepts top-level XML tags.
[DriverWorks API reference](https://snap-one.github.io/docs-driverworks-api/#miscellaneous-interface-getdriverconfiginfo)

## DriverWorks API versions

The OS check reads when each DriverWorks call was introduced from the Control4
definitions, the same release as the [proxy rules](checks.md#proxies), at the
version the project pins. `driverforge api-versions` prints that table as JSON
for Harness and other tooling: `versions` maps keys such as `C4:SendToProxy` to
an OS version, and `no_stated_version` lists documented calls whose pages
don't state their introduction version. Offline with no definitions cached,
the OS check reads the minimum OS but doesn't check the calls, warning
`api_versions_unavailable` with the reason, and `driverforge api-versions`
fails with `definitions_unavailable`.
