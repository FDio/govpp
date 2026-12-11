
# Build vpp_stats_fs

.PHONY: install
install:
	@./install.sh install

.PHONY: check-build
check-build:
	@./install.sh check-build

.PHONY: start
start:
	@./install.sh start

.PHONY: clean
clean:
	@./install.sh clean

.PHONY: help
help:
	@./install.sh help

.PHONY: test-stats-fs
test-stats-fs:
	@VPP_DIR="$(VPP_DIR)" ./test-stats-fs.sh

.PHONY: force-unmount
force-unmount:
	@./install.sh unmount

.PHONY: stop
stop:
	@./install.sh stop
