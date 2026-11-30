CONTROLLER_GEN_VERSION ?= v0.21.0
CONTROLLER_GEN := go run sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_GEN_VERSION)
.PHONY: generate manifests test build
generate:
	$(CONTROLLER_GEN) object paths=./api/...
manifests:
	$(CONTROLLER_GEN) crd paths=./api/... output:crd:artifacts:config=config/crd/bases
test:
	go test ./...
build:
	go build ./cmd/operator
