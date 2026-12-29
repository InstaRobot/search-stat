.PHONY: check format-check
check: format-check
	go mod verify
	go vet ./...
	go test -race -count=1 ./...

format-check:
	@files="$$(find . -type f -name '*.go' -not -path './.git/*' -not -path './vendor/*' -exec gofmt -l {} +)" || exit 1; \
	if [ -n "$$files" ]; then printf 'gofmt required:\n%s\n' "$$files"; exit 1; fi

.PHONY: container-smoke
container-smoke:
	sh scripts/container-smoke.sh
