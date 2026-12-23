# Lighthouse

Read docs/SPEC.md before changing any screen, and use the skills table in its section 0. `docs/mockup.html` shows the layout.

Build and test:

```bash
go vet ./...
go test ./...
go build -o lighthouse ./cmd/updmon
```

CI also runs `CGO_ENABLED=1 go test -race ./...`, 32-bit builds (`GOARCH=386`, `GOARCH=arm GOARM=7`, both with `CGO_ENABLED=0`) and `docker build .`.

Run it locally with `UPDMON_DATA=<empty folder> UPDMON_TLS=off UPDMON_ADDR=127.0.0.1:8080 UPDMON_SETUP_CODE=<any code> ./lighthouse`.
