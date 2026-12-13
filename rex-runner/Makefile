BIN := feedbackkit-runner
LEGACY_BIN := rex-runner
INSTALL_DIR ?= $(HOME)/.local/bin
GIT_TEMPLATE_DIR ?= $(HOME)/.local/share/$(BIN)/git-template
RUNNER_STATE_DIR ?= $(or $(FEEDBACK_RUNNER_STATE_DIR),$(FEEDBACK_REX_STATE_DIR),$(HOME)/Library/Application Support/feedbackkit-rex-runner)
OUT ?= bin/$(BIN)

# What `feedbackkit-runner version` prints. An empty value shows as "unknown".
GIT_SHA ?= $(shell git rev-parse HEAD 2>/dev/null)
GIT_DIRTY ?= $(if $(GIT_SHA),$(if $(shell git status --porcelain -- .),true,false))
BUILD_TIME ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
LDFLAGS = -X main.buildSHA=$(GIT_SHA) -X main.buildTime=$(BUILD_TIME) -X main.buildDirty=$(GIT_DIRTY)

.PHONY: build test fmt vet install clean

build:
	go build -ldflags "$(LDFLAGS)" -o $(OUT) ./cmd/feedbackkit-runner

test:
	PYTHONDONTWRITEBYTECODE=1 python3 -m unittest discover -s scripts
	go test -race -count=1 ./...

fmt:
	gofmt -w .

vet:
	go vet ./...

install: build
	python3 git-template/configure.py "$(RUNNER_STATE_DIR)/config.json" "$(GIT_TEMPLATE_DIR)"
	mkdir -p "$(GIT_TEMPLATE_DIR)/hooks"
	install -m 0755 git-template/hooks/pre-push "$(GIT_TEMPLATE_DIR)/hooks/pre-push.tmp"
	mv -f "$(GIT_TEMPLATE_DIR)/hooks/pre-push.tmp" "$(GIT_TEMPLATE_DIR)/hooks/pre-push"
	mkdir -p $(INSTALL_DIR)
	install -m 0755 $(OUT) $(INSTALL_DIR)/$(BIN).tmp
	mv -f $(INSTALL_DIR)/$(BIN).tmp $(INSTALL_DIR)/$(BIN)
	ln -sfn $(BIN) $(INSTALL_DIR)/$(LEGACY_BIN)

clean:
	rm -rf bin
