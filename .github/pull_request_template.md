<!--
Thanks for contributing to Testkube!
The PR title must use Conventional Commits, e.g. "fix(cli): correct JSON output".
New here? See CONTRIBUTING.md.
-->

## What and why

<!-- What does this change, and what problem does it solve? -->

Fixes #

## How it was tested

<!-- Commands you ran and what you saw. If it fixes a bug without a new test,
     write "No regression test: <reason>". -->

## User-facing impact

<!-- Delete the lines that do not apply. -->

- Breaking change: <!-- what breaks and how to migrate -->
- Helm chart change needed: <!-- new value, Secret or permission -->
- Docs: <!-- link to the kubeshop/testkube-docs PR -->
- None

## Checklist

- [ ] `make lint` and `make unit-tests` pass locally
- [ ] Generated code is regenerated and committed, not hand-edited (`make generate`)
- [ ] New behaviour has a test
- [ ] I have read [CONTRIBUTING.md](https://github.com/kubeshop/testkube/blob/main/CONTRIBUTING.md)
