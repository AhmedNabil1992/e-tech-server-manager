# Contributing

Thanks for helping. Anyone can open an issue or a pull request.

## Issues

[Open an issue](https://github.com/MagdyElsayyad/mg-server-manager/issues/new/choose) for a bug or a feature idea. Search the existing ones first. Remove passwords, tokens, domains and IP addresses from logs and screenshots before posting them.

For a security problem, do not open an issue: see [SECURITY.md](SECURITY.md).

## Pull requests

1. Fork the repository and create a branch from `master`.
2. Make your change, with a test when it changes behaviour.
3. Run the checks below.
4. Open a pull request that says what changed and why.

For a large change, open an issue first so we can agree on the approach.

[CHANGELOG.md](CHANGELOG.md) is generated from commit subjects, so do not edit it. Start each subject with what the change does: `Add`, `Fix`, `Remove`, `Harden`, or another verb for a change.

## Build and test

You need Go (the version in `go.mod`) or Docker.

```bash
gofmt -l .      # your changed files should not be listed
go vet ./...
go test ./...
docker build -t mg-server-gate:local .
```

Without Go installed:

```bash
docker run --rm -v "$PWD:/src" -w /src golang:1.26-alpine sh -c 'go vet ./... && go test ./...'
```

To try the image on a Linux server, see "Build on the server instead" in the [README](README.md).

## License

By contributing, you agree that your contribution is licensed under the [MIT License](LICENSE).
