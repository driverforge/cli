# Driver compatibility

Declare the Control4 OS releases and proxy types a driver targets in
`.driverforge/config.json`.

```json
{
  "supportedOs": ["3.4.2", "4.3.2"],
  "proxies": ["light_v2"]
}
```

`driverforge new` and `driverforge init` collect compatibility when they set up
a project. Template authors can set both fields in `template.json`. In scripts,
pass `--supported-os 3.4.2,4.3.2 --proxies light_v2`. Use `--proxies none` or an
empty array to declare a driver with no proxies.

Run `driverforge validate` to compare the configured proxy set with the
top-level `<proxies>` in `driver.xml` and check Lua API calls. Run
`driverforge validate os` to check calls alone. Calls requiring a newer release
are reported with their source locations and documented versions. Protect
optional APIs with a runtime feature check such as
`if C4.GetDriverConfigInfoById then`, or add an inline
`-- driverforge:ignore-os C4:GetDriverConfigInfoById` comment after verifying
compatibility on the target controller. Calls whose versions are unknown are
reported for review. Static analysis covers direct calls with statically
named C4 members, including bracket notation with a string key.

`driverforge build` packages the oldest configured release in the top-level
`<minimum_os_version>` element. It warns if the authored value differs. Composer
refuses to add or update a driver whose minimum is newer than the controller.
Director can still load it. `driverforge deploy` checks the controller's reported
OS before uploading and supports `--force` for deliberate testing.

The XML element is an undocumented Control4 compatibility declaration.
Driver code can read it with `C4:GetDriverConfigInfo("minimum_os_version")`
after initialization. The API accepts top-level XML tags.
[DriverWorks API reference](https://snap-one.github.io/docs-driverworks-api/#miscellaneous-interface-getdriverconfiginfo)

## DriverWorks API versions

The CLI embeds `pkg/c4api/versions.json` and exports the same JSON with
`driverforge validate os --api-versions`. Harness and other tooling can consume
`versions` using keys such as `C4:SendToProxy`. `no_stated_version` lists
documented host calls whose pages do not state their introduction versions.

Regenerate the data from a checkout of the
[DriverWorks API source](https://github.com/snap-one/docs-driverworks-api) with
`node scripts/gen-c4-api-versions.js /path/to/docs-driverworks-api`. The data
records the upstream revision and only call identifiers and version facts.
