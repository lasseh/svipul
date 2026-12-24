# PREFIX is the prefix on the targetsystem
# DESTDIR can be used to prefix ALL paths, e.g., to do a dummy-install in a
# fake root dir, e.g., for building packages. Users mainly want PREFIX

PREFIX=/usr/local
DOCDIR=${PREFIX}/share/doc/svipul

GIT_DESCRIBE:=$(shell git describe --always --tag --dirty)
# v0.1.2-1-gd00c0c1 gives 0.1.2.1.gd00c0c1: newer than 0.1.2, older than 0.1.3
VERSION_NO=$(shell echo ${GIT_DESCRIBE} | sed 's/^v//; s/-/./g')
OS:=$(shell uname -s | tr A-Z a-z)
ARCH:=$(shell uname -m)

binaries: svipul-snmp svipul-addjob

build: binaries

man: svipul-snmp.1 svipul-addjob.1

all: binaries man

svipul-snmp: $(wildcard *.go */*.go */*/*.go go.mod)
	@echo 🤸 go build !
	@CGO_ENABLED=0 go build -o svipul-snmp ./cmd/svipul-snmp

svipul-addjob: $(wildcard *.go */*.go */*/*.go go.mod)
	@echo 🤸 go build addjobb !
	@CGO_ENABLED=0 go build -o svipul-addjob ./cmd/svipul-addjob

%.1: docs/man/%.rst
	@echo 🎢 Generating man-file $@
	@rst2man < $< > $@

notes: docs/NEWS
	@echo ⛲ Extracting release notes.
	@./build/release-notes.sh $$(echo ${GIT_DESCRIBE} | sed s/-dirty//) > notes

install: binaries man
	@echo 🙅 Installing
	@install -D -m 0755 svipul-snmp ${DESTDIR}${PREFIX}/bin/svipul-snmp
	@install -D -m 0755 svipul-addjob ${DESTDIR}${PREFIX}/bin/svipul-addjob
	@install -D -m 0644 svipul-snmp.1 ${DESTDIR}${PREFIX}/share/man/man1/svipul-snmp.1
	@install -D -m 0644 svipul-addjob.1 ${DESTDIR}${PREFIX}/share/man/man1/svipul-addjob.1
	@# A config that is there already is somebody's. snmp.toml holds the
	@# broker's password.
	@test -e ${DESTDIR}/etc/svipul/output.d/default.json || install -D -m 0644 docs/examples/output/default.json ${DESTDIR}/etc/svipul/output.d/default.json
	@test -e ${DESTDIR}/etc/svipul/snmp.toml || install -D -m 0640 docs/examples/snmp.toml ${DESTDIR}/etc/svipul/snmp.toml
	@install -D -m 0644 mibs/modules/* -t ${DESTDIR}${PREFIX}/share/svipul/mibs/
	@install -D -m 0644 build/svipul-snmp.service ${DESTDIR}${PREFIX}/lib/systemd/system/svipul-snmp.service
	@sed -i 's|^ExecStart=/usr/|ExecStart=${PREFIX}/|' ${DESTDIR}${PREFIX}/lib/systemd/system/svipul-snmp.service
	@cd docs; \
	find . -type f -exec install -D -m 0644 {} ${DESTDIR}${DOCDIR}/{} \;
	@install -D -m 0644 README.rst LICENSE -t ${DESTDIR}${DOCDIR}/

build/redhat-svipul.spec: build/redhat-svipul.spec.in FORCE
	@echo  ❕Building spec-file
	@cat $< | sed "s/xxVxx/${GIT_DESCRIBE}/g; s/xxARCHxx/${ARCH}/g; s/xxVERSION_NOxx/${VERSION_NO}/g" > $@
	@if [ ! -f /etc/redhat-release ]; then echo 🆒 Adding debian-workaround for rpm build; sed -i 's/^BuildReq/\#Debian hack, auto-commented out: BuildReq/g' $@; fi

rpm: build/redhat-svipul.spec
	@echo 🎇 Triggering huge-as-heck rpm build
	@# make does not see that a new tag changes the version in them
	@rm -f svipul-snmp svipul-addjob
	@mkdir -p rpm-prep/BUILDROOT
	@# _unitdir is what RHEL has; set, so a build host without systemd's
	@# rpm macros puts the unit there too
	@rpmbuild --quiet --bb \
		--nodebuginfo \
		--build-in-place \
		--define "_rpmdir $$(pwd)" \
		--define "_topdir $$(pwd)" \
		--define "_unitdir /usr/lib/systemd/system" \
		--buildroot "$$(pwd)/rpm-prep/BUILDROOT" \
		build/redhat-svipul.spec
	@cp ${ARCH}/svipul-${VERSION_NO}-1.${ARCH}.rpm .
	@echo ⭐ RPM built: ./svipul-${VERSION_NO}-1.${ARCH}.rpm

DIST=svipul-${GIT_DESCRIBE}-$(shell go env GOOS)-$(shell go env GOARCH).tar.gz

# The tree make install gives, for a host that takes no RPM: the same
# files. Owned by root in the tarball; --owner and --group need GNU tar.
dist:
	@echo 📦 Packing the installed tree
	@rm -rf dist-prep svipul-snmp svipul-addjob # see rpm
	@$(MAKE) --no-print-directory install DESTDIR=$$(pwd)/dist-prep PREFIX=/usr
	@tar -C dist-prep --owner=0 --group=0 --numeric-owner -czf ${DIST} .
	@echo ⭐ Tarball built: ./${DIST}

# Checks, then tags. The tag on GitHub starts .github/workflows/release.yml.
release:
	@test -n "${VERSION}" || { echo "usage: make release VERSION=vX.Y.Z"; exit 1; }
	@test -z "$$(git status --porcelain)" || { echo "the tree is not clean"; exit 1; }
	@./build/release-notes.sh ${VERSION} | grep -q . || { echo "docs/NEWS has no entry for ${VERSION}"; exit 1; }
	@! git rev-parse -q --verify refs/tags/${VERSION} >/dev/null || { echo "${VERSION} is tagged already"; exit 1; }
	@$(MAKE) --no-print-directory check
	@git tag -a ${VERSION} -m "svipul ${VERSION}"
	@echo ⭐ Tagged ${VERSION}. To release it: git push origin ${VERSION}

clean:
	@echo 💩Cleaning up
	@rm -f svipul-snmp svipul-addjob
	@rm -f svipul-snmp.1 svipul-addjob.1
	@rm -rf agenttest dist-prep svipul-*.tar.gz notes

check: test vet lint doccheck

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

fmtfix:
	@echo 🎨 Fixing formating
	@golangci-lint fmt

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
	@# shortcut: gomib has no tag on github.com/gosnmp/gomib yet, so -u
	@# does not move it; drop this line once it has one
	@go get github.com/gosnmp/gomib@main
	@# -u does not move a replace either (D24). Take the fork's newest tag.
	@# Not @latest: that is v0.31.4, since its own tags count as
	@# pre-releases. direct, as the proxy can be late with a new tag.
	@go mod edit -replace=github.com/telenornms/skogul=github.com/lasseh/skogul@$$(GOPROXY=direct go list -m -versions github.com/lasseh/skogul | tr ' ' '\n' | grep -e -lasseh | tail -1)
	@go mod tidy

tidy:
	@echo 🧽 Checking that go.mod and go.sum are tidy
	@go mod tidy
	@git diff --exit-code go.mod go.sum

vulncheck:
	@echo 🛡 Scanning for known vulnerabilities
	@govulncheck ./... || test $$? -eq 3
	@# Fails only on what an upgrade would fix. hamba/avro, which Skogul
	@# brings in, has three that nobody will fix: it is archived.
	@json=$$(govulncheck -format json ./...) && \
	fixed=$$(printf '%s\n' "$$json" | jq -r '.finding | select(.fixed_version and .trace[0].function) | "\(.osv): fixed in \(.trace[0].module) \(.fixed_version)"') && \
	{ [ -z "$$fixed" ] || { printf '%s\n' "$$fixed" | sort -u; exit 1; }; }

fix:
	@echo 🪄 Applying go fix modernizers
	@go fix ./...

FORCE:

.PHONY: mibs clean test bench help install rpm release dist upgrade tidy vulncheck fix lint build agenttest doccheck hooks
