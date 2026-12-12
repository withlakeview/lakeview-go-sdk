# Tests

- Tests are held to the same standard as the code. A test name says the behaviour it proves.
- No test touches the network or really waits: give the client a `RoundTripper` and replace its `sleep`. `httptest` servers are for what only a real connection shows, such as redirects and a body cut short.
- The shared cases in `conformance/` are run by `TestConformance`. Behaviour the cases cannot show ("Not in the cases" in `conformance/README.md`) has its own test in `sdk_test.go`.
- `spec_test.go` ties the code to the spec: the generated files are current, every name in `names.json` is a method, the error kinds and webhook events are the spec's.
- A test that asserts something is absent also proves the action ran.
- Run `bash scripts/check.sh` before a push; the pre-push hook runs the same.
