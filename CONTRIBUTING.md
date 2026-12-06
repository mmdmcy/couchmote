# Contributing to CouchMote

CouchMote is intentionally small.
Keep the control surface focused on safe, comfortable media use from a phone, and keep the program free of third-party Go modules.

Before opening a change, run:

```sh
gofmt -l .
go vet ./...
GOOS=windows go vet ./...
go test ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o /dev/null .
```

Tests use fakes; they must not start a browser, open a network connection or change the machine.

Do not commit browser profiles, pairing or session state, `.env` files, cookies or logs.
A change that adds a command, an HTTP endpoint, a browser capability or network exposure includes a short security note and tests.
A new dependency needs a reason in the README that the standard library cannot meet.
