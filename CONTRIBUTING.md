# Contributing

Thanks for helping with `airo`. Before you change code, read
[AGENTS.md](AGENTS.md) for the layout and rules, and
[DESIGN.md](DESIGN.md) for how commands look and behave.

## Pull requests

- Keep a pull request to one change, and update the [README](README.md)
  when behavior changes.
- Run the checks below; CI runs them too.

```sh
go mod tidy -diff
go vet ./...
go test -race ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.9.0 ./...
```

## This repository is public

Commits, pull requests, issues and comments are public, and edits keep
their history.

- Use made-up names such as `acme`, `beta` and `example.com`, never a
  customer, tenant, person or email address.
- Don't describe a security weakness that is not fixed and released, in
  airo or in the platform. Report it as [SECURITY.md](SECURITY.md) says.
