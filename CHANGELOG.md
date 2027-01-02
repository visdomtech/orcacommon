# Changelog

## Unreleased

### ⚠ BREAKING CHANGES

* **postgres:** remove implicit SIGINT/SIGTERM handling and `WaitForGracefulShutdown`; applications now own shutdown ordering and call `ClosePools(ctx)` or `ClosePoolWithKey(ctx, key)` explicitly.

### Features

* **appconfig:** add layered JSON configuration with environment overrides, substitution, and Secret Manager resolvers
* **postgres:** add `ClosePools(ctx)` for idempotent process-wide pool and embedded-instance cleanup

## [0.19.3](https://github.com/visdomtech/orcacommon/compare/v0.19.2...v0.19.3) (2027-01-02)


### ⚠ BREAKING CHANGES

* a CSPConfig that leaves these lists empty now gets a 'self'-only policy instead of the doublefin/Google one. Consumers relying on the old fallbacks (doublefin.ai declares only script-src and connect-src; orcaagents inherits from an empty stored row) must declare their full policy before upgrading.

### Bug Fixes

* tweak the CSP config of litespaserver ([#65](https://github.com/visdomtech/orcacommon/issues/65)) ([6af2335](https://github.com/visdomtech/orcacommon/commit/6af2335b69af7198566dc6570b124df97f073e36))


### Miscellaneous Chores

* release 0.19.3 ([f031abf](https://github.com/visdomtech/orcacommon/commit/f031abf00ef937dfa9ae737be73508140cd2d641))

## [0.19.2](https://github.com/visdomtech/orcacommon/compare/v0.19.1...v0.19.2) (2026-12-30)


### Bug Fixes

* central auth ([#64](https://github.com/visdomtech/orcacommon/issues/64)) ([8c970d0](https://github.com/visdomtech/orcacommon/commit/8c970d07808c5e5f218faf360a9bad742f98ad44))
* **go.mod:** restore go 1.27.0 for go mod tidy idempotency ([99b6131](https://github.com/visdomtech/orcacommon/commit/99b6131b0212a27c8ceaeffc1cc4a18643228a32))

## [0.19.1](https://github.com/visdomtech/orcacommon/compare/v0.19.0...v0.19.1) (2026-12-26)


### Bug Fixes

* **postgres:** migrate embedded-postgres to v2.0.1 ([#61](https://github.com/visdomtech/orcacommon/issues/61)) ([8b1d056](https://github.com/visdomtech/orcacommon/commit/8b1d0563e71d9b53f9d4ebc9994843257774890c))

## [0.19.0](https://github.com/visdomtech/orcacommon/compare/v0.18.4...v0.19.0) (2026-12-22)


### Features

* **litespaserver:** allow custom version manager implementations ([#58](https://github.com/visdomtech/orcacommon/issues/58)) ([bbe893b](https://github.com/visdomtech/orcacommon/commit/bbe893b78b78144ab75606cc405f326a52fd00f9))

## [0.18.4](https://github.com/visdomtech/orcacommon/compare/v0.18.3...v0.18.4) (2026-12-16)


### Bug Fixes

* **postgres:** fast-shutdown embedded Postgres with SIGINT ([#56](https://github.com/visdomtech/orcacommon/issues/56)) ([4764388](https://github.com/visdomtech/orcacommon/commit/476438879591c52860b693c31c6e68b752012d88))

## [0.18.3](https://github.com/visdomtech/orcacommon/compare/v0.18.2...v0.18.3) (2026-12-16)


### Bug Fixes

* **postgres:** add explicit pool shutdown ([#55](https://github.com/visdomtech/orcacommon/issues/55)) ([9bf73c2](https://github.com/visdomtech/orcacommon/commit/9bf73c2ccf30bbcf10ca85736544eaca94df2382))
* proper time since duration calculation and add detail postgres termination log ([eb99940](https://github.com/visdomtech/orcacommon/commit/eb999403dcc77de365be984996370422d5c579bf))

## [0.18.2](https://github.com/visdomtech/orcacommon/compare/v0.18.1...v0.18.2) (2026-12-15)


### Bug Fixes

* **postgres:** keep embedded Postgres binaries out of the wiped runtime dir ([#52](https://github.com/visdomtech/orcacommon/issues/52)) ([2561bf6](https://github.com/visdomtech/orcacommon/commit/2561bf65f36ce3625f62ba9243cf13b28825ee03))

## [0.18.1](https://github.com/visdomtech/orcacommon/compare/v0.18.0...v0.18.1) (2026-12-13)


### Bug Fixes

* remove dev docs and upgrade go mods ([#50](https://github.com/visdomtech/orcacommon/issues/50)) ([af5015c](https://github.com/visdomtech/orcacommon/commit/af5015c424d34ee6559ea0b46cc3a49a2ea273e3))

## [0.18.0](https://github.com/visdomtech/orcacommon/compare/v0.17.0...v0.18.0) (2026-12-12)


### Features

* **litespaserver:** add an index HTML transform hook ([#49](https://github.com/visdomtech/orcacommon/issues/49)) ([d4158fc](https://github.com/visdomtech/orcacommon/commit/d4158fcfd4a99b893f1c89a98615f1f0d8fd97a1))

## [0.17.0](https://github.com/visdomtech/orcacommon/compare/v0.16.0...v0.17.0) (2026-12-06)


### Features

* **appconfig:** add typed startup reader ([#46](https://github.com/visdomtech/orcacommon/issues/46)) ([55f9e0c](https://github.com/visdomtech/orcacommon/commit/55f9e0cb9417b618c6e6fe578360f7295504fa39))

## [0.16.0](https://github.com/visdomtech/orcacommon/compare/v0.15.0...v0.16.0) (2026-12-05)


### Features

* **postgres:** add RebaselineLastMigration config field and plumbing ([#34](https://github.com/visdomtech/orcacommon/issues/34)) ([5fd6730](https://github.com/visdomtech/orcacommon/commit/5fd67305cd00c1d533382798e2e6b688430e452a))
* **postgres:** add repeatable SQL migrations ([#45](https://github.com/visdomtech/orcacommon/issues/45)) ([949fcdd](https://github.com/visdomtech/orcacommon/commit/949fcdd244136728a9a8c9a3454bf8151279005d))

## [0.15.0](https://github.com/visdomtech/orcacommon/compare/v0.14.1...v0.15.0) (2026-12-03)


### Features

* **appconfig:** add ENV fallback defaults ([#41](https://github.com/visdomtech/orcacommon/issues/41)) ([5e2c8bb](https://github.com/visdomtech/orcacommon/commit/5e2c8bba682c69ed1584e86ea0d1634606edac6b))

## [0.14.1](https://github.com/visdomtech/orcacommon/compare/v0.14.0...v0.14.1) (2026-12-03)


### Bug Fixes

* **postgres:** build on Windows again by moving waitpid into utils ([#38](https://github.com/visdomtech/orcacommon/issues/38)) ([028d2d2](https://github.com/visdomtech/orcacommon/commit/028d2d25797265b1151057f065f608747320f705))

## [0.14.0](https://github.com/visdomtech/orcacommon/compare/v0.13.0...v0.14.0) (2026-11-28)


### Features

* **appconfig:** add layered JSON config with ENV and Secret Manager resolvers ([#36](https://github.com/visdomtech/orcacommon/issues/36)) ([d3ad88a](https://github.com/visdomtech/orcacommon/commit/d3ad88aefb9180ca55867529d477b66e9e7912a7))

## [0.13.0](https://github.com/visdomtech/orcacommon/compare/v0.11.0...v0.13.0) (2026-11-08)


### Features

* **lazy:** add generic thread-safe lazy initializer ([4972b7f](https://github.com/visdomtech/orcacommon/commit/4972b7f18b3363dc49783cbe11ab3fc078dfa323))


### Bug Fixes

* update testing rules ([7f33269](https://github.com/visdomtech/orcacommon/commit/7f3326905e33986af5828fc245489878ec6f9c9e))

## [0.11.0](https://github.com/visdomtech/orcacommon/compare/v0.10.0...v0.11.0) (2026-10-21)


### Features

* **postgres:** redirect embedded postgres server output to log file ([#33](https://github.com/visdomtech/orcacommon/issues/33)) ([cb8bcc5](https://github.com/visdomtech/orcacommon/commit/cb8bcc5dfcddf842ce90db63b776f314f2e71830))


### Bug Fixes

* **postgres:** make embedded start timeout configurable for tests ([#31](https://github.com/visdomtech/orcacommon/issues/31)) ([3ffb518](https://github.com/visdomtech/orcacommon/commit/3ffb518fceea8d67ab61b9a379de0505162027f7))

## [0.10.0](https://github.com/visdomtech/orcacommon/compare/v0.9.0...v0.10.0) (2026-10-20)


### Features

* **postgres:** run migrations on every OpenPoolWithKey return path ([#29](https://github.com/visdomtech/orcacommon/issues/29)) ([518f9ee](https://github.com/visdomtech/orcacommon/commit/518f9ee07fd528605c27d19f1dfe80abc67a7b53))

## [0.9.0](https://github.com/visdomtech/orcacommon/compare/v0.8.0...v0.9.0) (2026-10-19)


### Features

* **postgres:** add pool registry for lifecycle management and reopen support ([#27](https://github.com/visdomtech/orcacommon/issues/27)) ([48677b5](https://github.com/visdomtech/orcacommon/commit/48677b551e1b90ea2dac19f4c0d882d4b0cd3511))

## [0.8.0](https://github.com/visdomtech/orcacommon/compare/v0.7.2...v0.8.0) (2026-10-19)


### Features

* **postgres:** add ClosePoolWithKey for keyed pool teardown ([#25](https://github.com/visdomtech/orcacommon/issues/25)) ([689426c](https://github.com/visdomtech/orcacommon/commit/689426c93bb130fafd38023d8c788aa2832d0549))

## [0.7.2](https://github.com/visdomtech/orcacommon/compare/v0.7.1...v0.7.2) (2026-09-15)


### Bug Fixes

* remove EPHEMERAL_ prefix from Config env tags for envPrefix embedding ([#23](https://github.com/visdomtech/orcacommon/issues/23)) ([1aa965c](https://github.com/visdomtech/orcacommon/commit/1aa965c47d8c39bbddbba6e7f7aa8257aee0a35f))

## [0.7.1](https://github.com/visdomtech/orcacommon/compare/v0.7.0...v0.7.1) (2026-09-15)


### Bug Fixes

* tweak ephemeral auth signing key ([#21](https://github.com/visdomtech/orcacommon/issues/21)) ([e164654](https://github.com/visdomtech/orcacommon/commit/e164654cceaa7bb1e918da12e67851cd39dcce44))

## [0.7.0](https://github.com/visdomtech/orcacommon/compare/v0.6.0...v0.7.0) (2026-09-14)


### Features

* **ephemeralauth:** ephemeral token auth ([#18](https://github.com/visdomtech/orcacommon/issues/18)) ([bd2d333](https://github.com/visdomtech/orcacommon/commit/bd2d333c7e10f1adfb78f4633aa6b45492fd9901))

## [0.6.0](https://github.com/visdomtech/orcacommon/compare/v0.5.0...v0.6.0) (2026-09-10)


### Features

* **litespaserver:** add thread-safe SetCSP for hot-reload of CSP config ([b436a49](https://github.com/visdomtech/orcacommon/commit/b436a495bf2a8b29eae9332ae31049b4dfca75b8))


### Bug Fixes

* **postgres:** force-kill embedded postgres on graceful shutdown failure ([#16](https://github.com/visdomtech/orcacommon/issues/16)) ([67bd3cd](https://github.com/visdomtech/orcacommon/commit/67bd3cd9d0fdeca280d68c4bef31816f0e7c2140))

## [0.5.0](https://github.com/visdomtech/orcacommon/compare/v0.4.1...v0.5.0) (2026-09-06)


### Features

* **litespaserver:** add FrontendName for multi-version support ([#14](https://github.com/visdomtech/orcacommon/issues/14)) ([a4ad4df](https://github.com/visdomtech/orcacommon/commit/a4ad4df5ec3800f8eab51f2766670eb3c6a5c3f0))

## [0.4.1](https://github.com/visdomtech/orcacommon/compare/v0.4.0...v0.4.1) (2026-08-19)


### Bug Fixes

* allow out of order migration by set migrate.ExecOrderNonLinear ([88f6c7f](https://github.com/visdomtech/orcacommon/commit/88f6c7fbf16102535a11a1b35ff9614dee0ed964))

## [0.4.0](https://github.com/visdomtech/orcacommon/compare/v0.3.3...v0.4.0) (2026-08-03)


### Features

* add embedded postgres status check utilities ([#10](https://github.com/visdomtech/orcacommon/issues/10)) ([f0acdcd](https://github.com/visdomtech/orcacommon/commit/f0acdcd4ac2e95109c192e7ca9c5ee49f0c027dd))

## [0.3.3](https://github.com/visdomtech/orcacommon/compare/v0.3.2...v0.3.3) (2026-07-27)


### Bug Fixes

* **postgres:** support datapath query param for postgres:embedded: URL ([#8](https://github.com/visdomtech/orcacommon/issues/8)) ([461746f](https://github.com/visdomtech/orcacommon/commit/461746fcb38a55d563a1162261af830bedb81c7f))

## [0.3.2](https://github.com/visdomtech/orcacommon/compare/v0.3.1...v0.3.2) (2026-07-27)


### Bug Fixes

* track embedded Postgres instances and stop them in gracefulShutdown and improve mailgun ([#6](https://github.com/visdomtech/orcacommon/issues/6)) ([511f63a](https://github.com/visdomtech/orcacommon/commit/511f63a6acec9e8a8198bea047b6e9d7bb752cd0))

## [0.3.1](https://github.com/visdomtech/orcacommon/compare/v0.3.0...v0.3.1) (2026-07-27)


### Bug Fixes

* create a new release to fix the go.mod sum ([c9dfc65](https://github.com/visdomtech/orcacommon/commit/c9dfc65114c4cda498a2373c0a9938a6592dce36))

## [0.3.0](https://github.com/visdomtech/orcacommon/compare/v0.2.1...v0.3.0) (2026-07-27)


### Features

* **postgres:** add embedded postgres support ([b488776](https://github.com/visdomtech/orcacommon/commit/b4887763e0a5acaa522f8e453ded4645bf4b0d57))
* **utils:** add GetFreePort helper function ([991a69e](https://github.com/visdomtech/orcacommon/commit/991a69e8c13534d432a6fef10d59cff887d1adf3))


### Bug Fixes

* add shared email package with Mailgun client ([5b04a84](https://github.com/visdomtech/orcacommon/commit/5b04a84e7f4bc2e80e0b4bb3884fa5a805aa7785))
* address review findings for embedded postgres and GetFreePort ([562a085](https://github.com/visdomtech/orcacommon/commit/562a08536ab24ca3af5e14e759098207bdf52ef7))
* merge shared pool into the keyed pools ([6cbe4fa](https://github.com/visdomtech/orcacommon/commit/6cbe4fa76f04ad15f7a13284f4530315d254a561))

## [0.2.1](https://github.com/visdomtech/orcacommon/compare/v0.2.0...v0.2.1) (2026-07-19)


### Bug Fixes

* add RequestHost to return `x-forwarded-host` then `request.Host` ([9fe0f57](https://github.com/visdomtech/orcacommon/commit/9fe0f57e699bd35f68d087b637a8591b7030dbd4))

## [0.2.0](https://github.com/visdomtech/orcacommon/compare/v0.1.3...v0.2.0) (2026-07-13)


### Features

* **postgres:** guard against duplicate migration versions in embedDir ([439ff60](https://github.com/visdomtech/orcacommon/commit/439ff60804ae47b2ce8c966380a1e170b3857287))
