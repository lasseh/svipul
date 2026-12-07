# PREFIX is the prefix on the targetsystem
# DESTDIR can be used to prefix ALL paths, e.g., to do a dummy-install in a
# fake root dir, e.g., for building packages. Users mainly want PREFIX

PREFIX=/usr/local
DOCDIR=${PREFIX}/share/doc/svipul

GIT_DESCRIBE:=$(shell git describe --always --tag --dirty)
VERSION_NO=$(shell echo ${GIT_DESCRIBE} | sed s/[v-]//g)
OS:=$(shell uname -s | tr A-Z a-z)
ARCH:=$(shell uname -m)

binaries: svipul-snmp svipul-addjob

build: binaries

man: svipul-snmp.1 svipul-addjob.1

all: binaries man

svipul-snmp: $(wildcard *.go */*.go */*/*.go go.mod)
	@echo 🤸 go build !
	@go build -ldflags "-X main.versionNo=${VERSION_NO}" -o svipul-snmp ./cmd/svipul-snmp

svipul-addjob: $(wildcard *.go */*.go */*/*.go go.mod)
	@echo 🤸 go build addjobb !
	@go build -ldflags "-X main.versionNo=${VERSION_NO}" -o svipul-addjob ./cmd/svipul-addjob

%.1: docs/man/%.rst
	@echo 🎢 Generating man-file $@
	@rst2man < $< > $@

notes: docs/NEWS
	@echo ⛲ Extracting release notes.
	@./build/release-notes.sh $$(echo ${GIT_DESCRIBE} | sed s/-dirty//) > notes

install: svipul-snmp svipul-addjob
	@echo 🙅 Installing
	@install -D -m 0755 svipul-snmp ${DESTDIR}${PREFIX}/bin/svipul-snmp
	@install -D -m 0755 svipul-addjob ${DESTDIR}${PREFIX}/bin/svipul-addjob
	@install -D -m 0644 svipul-snmp.1 ${DESTDIR}${PREFIX}/share/man/man1/svipul-snmp.1
	@install -D -m 0644 svipul-addjob.1 ${DESTDIR}${PREFIX}/share/man/man1/svipul-addjob.1
	@install -D -m 0644 docs/examples/output/default.json ${DESTDIR}/etc/svipul/output.d/default.json
	@install -D -m 0644 docs/examples/snmp.toml ${DESTDIR}/etc/svipul/snmp.toml
	@install -D -m 0644 mibs/modules/* -t ${DESTDIR}${PREFIX}/share/svipul/mibs/
	@cd docs; \
	find . -type f -exec install -D -m 0644 {} ${DESTDIR}${DOCDIR}/{} \;
	@install -D -m 0644 README.rst LICENSE -t ${DESTDIR}${DOCDIR}/

build/redhat-svipul.spec: build/redhat-svipul.spec.in FORCE
	@echo  ❕Building spec-file
	@cat $< | sed "s/xxVxx/${GIT_DESCRIBE}/g; s/xxARCHxx/${ARCH}/g; s/xxVERSION_NOxx/${VERSION_NO}/g" > $@
	@if [ ! -f /etc/redhat-release ]; then echo 🆒 Adding debian-workaround for rpm build; sed -i 's/^BuildReq/\#Debian hack, auto-commented out: BuildReq/g' $@; fi

rpm: build/redhat-svipul.spec
	@echo 🎇 Triggering huge-as-heck rpm build
	@mkdir -p rpm-prep/BUILDROOT
	@DEFAULT_UNIT_DIR=/usr/lib/systemd/system ;\
	RPM_UNIT_DIR=$$(rpm --eval $%{_unitdir}) ;\
	if [ "$${RPM_UNIT_DIR}" = "$%{_unitdir}" ]; then \
	    echo "😭 _unitdir not set, setting _unitdir to $$DEFAULT_UNIT_DIR"; \
	    rpmbuild --quiet --bb \
	        --nodebuginfo \
	    	--build-in-place \
		--define "_rpmdir $$(pwd)" \
		--define "_topdir $$(pwd)" \
		--define "_unitdir $$DEFAULT_UNIT_DIR" \
		--buildroot "$$(pwd)/rpm-prep/BUILDROOT" \
		build/redhat-svipul.spec; \
	else \
	    rpmbuild --quiet --bb \
	        --nodebuginfo \
	    	--build-in-place \
		--define "_rpmdir $$(pwd)" \
		--define "_topdir $$(pwd)" \
		--buildroot "$$(pwd)/rpm-prep/BUILDROOT" \
		build/redhat-svipul.spec; \
	fi
	@cp x86_64/svipul-${VERSION_NO}-1.x86_64.rpm .
	@echo ⭐ RPM built: ./svipul-${VERSION_NO}-1.x86_64.rpm

clean:
	@echo 💩Cleaning up
	@rm -f svipul-snmp svipul-addjob
	@rm -f svipul-snmp.1 svipul-addjob.1
	@rm -rf agenttest

check: test fmtcheck vet lint doccheck

doccheck:
	@echo 📖 Parsing the reStructuredText docs
	@git ls-files '*.rst' | while read -r f; do docutils --halt=warning "$$f" >/dev/null || exit 1; done

hooks:
	@echo 🪝 Running make check before each commit from now on
	@git config core.hooksPath tools/hooks

lint:
	@echo 🧹 Linting
	@golangci-lint run ./...

mibs:
	@echo ✊ Grabbing mibs
	@tools/get_mibs.sh
vet:
	@echo 🔬 Vetting code
	@go vet ./...

fmtcheck:
	@echo 🦉 Checking format with gofmt -d -s
	@if [ "x$$(find . -name '*.go' -not -wholename './gen/*' -and -not -wholename './vendor/*' -exec gofmt -d -s {} +)" != "x" ]; then find . -name '*.go' -not -wholename './gen/*' -and -not -wholename './vendor/*' -exec gofmt -d -s {} +; exit 1; fi

fmtfix:
	@echo 🎨 Fixing formating
	@find . -name '*.go' -not -wholename './gen/*' -and -not -wholename './vendor/*' -exec gofmt -d -s -w {} +

test:
	@echo 🧐 Testing, without SQL-tests
	@go test -race -short ./...

agenttest:
	@echo 🐳 Running the vm example orders against snmpd and RabbitMQ in docker
	@GOOS=linux CGO_ENABLED=0 go build -o agenttest/bin/ ./cmd/svipul-snmp ./cmd/svipul-addjob
	@docs/snmpd-testing/docker/run.sh agenttest/bin agenttest/out

bench:
	@echo 🏋 Benchmarking
	@go test -run ^Bench -benchtime 1s -bench Bench ./... | grep Benchmark

covergui:
	@echo 🧠 Testing, with coverage analysis
	@go test -short -coverpkg ./... -covermode=atomic -coverprofile=coverage.out ./...
	@echo 💡 Generating HTML coverage report and opening browser
	@go tool cover -html coverage.out

upgrade:
	@echo 🚀 Upgrading the go line and every dependency
	@go get go@latest
	@go get -u ./...
	@# gosmi v0.4.4 panics parsing MIBs with a newer participle (TestLoading)
	@go get github.com/alecthomas/participle@v0.4.1
	@go mod tidy

tidy:
	@echo 🧽 Checking that go.mod and go.sum are tidy
	@go mod tidy
	@git diff --exit-code go.mod go.sum

vulncheck:
	@echo 🛡 Scanning for known vulnerabilities
	@govulncheck ./...

fix:
	@echo 🪄 Applying go fix modernizers
	@go fix ./...

FORCE:

.PHONY: clean test bench help install rpm release upgrade tidy vulncheck fix lint build agenttest doccheck hooks
