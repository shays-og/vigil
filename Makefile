# Vigil Makefile

BINARY_NAME=vigil
GO=go
GOFLAGS=-trimpath
VERSION?=0.1.0
IMG?=ghcr.io/vigil-io/vigil:$(VERSION)

.PHONY: all build test lint generate manifests docker-build docker-push install uninstall deploy

all: build

## Build the operator binary
build:
	$(GO) build $(GOFLAGS) -o bin/$(BINARY_NAME) ./cmd/vigil/...

## Run tests
test:
	$(GO) test ./... -v -coverprofile=coverage.out

## Run linter
lint:
	golangci-lint run ./...

## Generate deepcopy and other code
generate:
	controller-gen object:headerFile="hack/boilerplate.go.txt" paths="./..."

## Generate CRD manifests
manifests:
	controller-gen crd rbac:roleName=vigil-role webhook paths="./..." output:crd:artifacts:config=config/crd

## Build docker image
docker-build:
	docker build -t $(IMG) .

## Push docker image
docker-push:
	docker push $(IMG)

## Install CRDs into cluster
install: manifests
	kubectl apply -f config/crd/

## Uninstall CRDs from cluster
uninstall:
	kubectl delete -f config/crd/

## Deploy operator to cluster
deploy: manifests
	kubectl apply -f config/

## Run locally against current kubeconfig (for development)
run:
	$(GO) run ./cmd/vigil/... 

## Clean build artifacts
clean:
	rm -rf bin/ coverage.out

## Show help
help:
	@grep -E '^[a-zA-Z_-]+:.*?## .*$$' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "\033[36m%-20s\033[0m %s\n", $$1, $$2}'
