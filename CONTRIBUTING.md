# Contributing

Bug reports and small pull requests are welcome. Open an issue before you start on
something larger, so that nobody works on a change that does not fit.

## Before you open a pull request

These are the checks that CI runs:

```
gofmt -l .
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
go test -race ./...
```

A change of behaviour needs a test that fails without it. When what is read from
an activity changes on purpose, rewrite the golden file with
`go test -run Pinned -update .` and look at the difference.

## Test data

Everything in `testdata` is invented. Do not add recorded traffic: it holds names,
tenant ids and addresses that give access to files. Use the ids that are there
already (`tenant-1`, `29:user-1`, `contoso`), and make up what is missing.

## Rules of the code

- No option may switch off a check on an inbound activity.
- The bot's token is sent only through `checkConnectorURL`, and without redirects.
- No log line or error names a person, a conversation or a tenant, or carries a
  token or a file's address.
- A new dependency needs a good reason.

By contributing you agree that your work is licensed under the Apache License 2.0.
