# Contributing

Thank you for helping to improve the Akuity Crossplane provider.

To report a bug or to request a feature, open an [issue](https://github.com/akuity/provider-crossplane-akuity/issues). This project follows the [Code of Conduct](./CODE_OF_CONDUCT.md).

## Before you open a pull request

The [README](./README.md#local-development) shows how to run and test the provider on your machine.

CI runs `make lint`, `make test`, `make test-envtest`, `make example-lint` and `make check-diff` on pull requests. Run them before you push.

`make check-diff` fails when `make generate` changes a file. If you change a type in `apis/`, run `make generate` and commit the result.

## What to put in one pull request

Open a separate pull request for each kind of change in this table. A pull request that mixes them takes longer to review.

| Kind of change | Paths |
| --- | --- |
| Provider | `apis/`, `cmd/`, `internal/`, `package/`, `examples/`, `docs/`, `assets/`, `README.md`, `.gitignore` |
| Dependency update | `go.mod`, `go.sum` |
| Build and test scripts | `Makefile`, `build/`, `cluster/`, `hack/` |
| Repository files | `.github/`, `.golangci.yml`, `CODE_OF_CONDUCT.md`, `CONTRIBUTING.md`, `DCO`, `LICENSE`, `OWNERS.md` |

A provider change can include the `go.mod` and `go.sum` changes that its code needs.

Do not change the files in `internal/types/generated/`. These files are generated, and CI fails a pull request that changes them. If a field that you need is missing there, open an issue. If `make generate` changes a `zz_generated.deepcopy.go` file in that directory, do not commit the change. Open an issue.

Do not add symbolic links, Git submodules or `.gitattributes` files. Do not add a file or a directory at the top level of the repository. If your change needs one of these, open an issue first.

## Review and merge

1. CI runs on your pull request.
2. A maintainer reviews the head commit of your pull request.
3. The maintainers run the acceptance tests for that commit against the Akuity Platform.
4. When the tests pass, the maintainers merge your pull request.

The maintainers merge your pull request only if its head commit is still the commit that they reviewed. If you push a new commit, steps 2 and 3 start again for it.

A pull request that changes only repository files skips step 3.
