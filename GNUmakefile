TFPLUGINDOCS = go run github.com/hashicorp/terraform-plugin-docs/cmd/tfplugindocs@v0.25.0

default: test

build:
	go build -o terraform-provider-office365 .

install:
	go install .

test:
	go test -race -timeout 10m ./...

vet:
	go vet ./...

fmt-check:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)

docs:
	terraform fmt -recursive examples
	$(TFPLUGINDOCS) generate --provider-name office365

.PHONY: default build install test vet fmt-check docs
