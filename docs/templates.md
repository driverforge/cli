# Driver templates

Use `driverforge new <name>` to create a driver from a template. Use
`driverforge template render <out> --repo <repository> --values answers.json`
to preview a template in an empty directory. `--template` selects a directory
in the repository. For a preview, `--name` supplies the project name used to
derive built-in variables.

## Template manifest

A template declares its questions and file rules in `template.json`.

```json
{
  "variables": {
    "vendor": { "required": true },
    "optionalModules": { "type": "boolean", "default": false },
    "modules": {
      "type": "multiselect",
      "choices": ["crypto", "lights"],
      "when": { "optionalModules": true }
    },
    "logStyle": {
      "type": "select",
      "choices": ["quiet", "verbose"],
      "default": "quiet"
    }
  },
  "files": {
    "CHANGELOG.md": { "writeOnce": true },
    "src/crypto.lua": { "when": { "modules": "crypto" } }
  }
}
```

Question types are `string`, `boolean`, `select`, and `multiselect`.
An omitted type means `string`. An optional `description` labels the
interactive question. A `when` object requires every listed answer to match.
For multi-select answers, a condition matches a member of the list. File
rules use paths relative to the template directory, before substitution.

Pass a JSON object with `--values` to answer questions in a script. Use
booleans and arrays for yes/no and multi-select answers. `--set` overrides
the values file. For example, use `--set optionalModules=yes --set modules=crypto,lights`.
Required questions whose conditions match need an answer or a default.

File names and text can use `${name}`, `${slug}`, `${id}`, `${title}`,
`${year}`, and declared variables. Write `$${` for a literal `${`.
Files ending in `.tmpl` also support Go `text/template` blocks. For example,
`{{ range .modules }}{{ . }}{{ end }}` iterates the selected modules.
The generated file name omits the `.tmpl` suffix.

## Updating a project

`driverforge new` records the template repository, revision, and resolved
answers in `.driverforge/config.json`. Use variables for values that are
safe to commit.

Run `driverforge upgrade` to see whether the template has changed. Select its
row or run `driverforge upgrade --apply template --branch update-template`.
The upgrade uses the old and new rendered template to merge into the clean
Git worktree. Files marked `writeOnce` in either revision remain as authored.
Resolve reported Git conflicts before committing the upgrade.
