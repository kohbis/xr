.PHONY: build test lint lint-fix release-dry-run check-version tag release

build:
	go build -o xr .

test:
	go test ./...

lint:
	golangci-lint run

lint-fix:
	golangci-lint run --fix

release-dry-run:
	goreleaser release --snapshot --clean

# V is the version without the leading v, such as 1.2.3 or 1.2.3-rc.1, so that
# the tag is v$(V). Checked before any git command runs.
check-version:
	@printf '%s' "$(V)" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$$' || (echo "error: V must be a version such as 1.2.3, without the leading v (got '$(V)')" && exit 1)

tag: check-version
	@test "$$(git branch --show-current)" = "main" || (echo "error: not on main branch" && exit 1)
	@git fetch --tags origin main
	@test "$$(git rev-parse HEAD)" = "$$(git rev-parse origin/main)" || (echo "error: local main is not up to date with origin/main" && exit 1)
	@test "$$(git show-ref --tags --quiet --verify refs/tags/v$(V); echo $$?)" -ne 0 || (echo "error: tag v$(V) already exists" && exit 1)
	git tag -a v$(V) -m "Release v$(V)"
	@echo "Created tag v$(V). Run 'git push origin v$(V)' to trigger release."

release: check-version
	@test "$$(git branch --show-current)" = "main" || (echo "error: not on main branch" && exit 1)
	@git fetch --tags origin main
	@test "$$(git rev-parse HEAD)" = "$$(git rev-parse origin/main)" || (echo "error: local main is not up to date with origin/main" && exit 1)
	@gh release view v$(V) >/dev/null 2>&1 && (echo "error: release v$(V) already exists" && exit 1) || true
	@if git show-ref --tags --quiet --verify refs/tags/v$(V); then \
		echo "Tag v$(V) already exists. Skipping tag creation."; \
	else \
		git tag -a v$(V) -m "Release v$(V)"; \
	fi
	@if git ls-remote --exit-code --tags origin refs/tags/v$(V) >/dev/null 2>&1; then \
		echo "Tag v$(V) already exists on origin. Skipping push."; \
	else \
		git push origin v$(V); \
	fi
