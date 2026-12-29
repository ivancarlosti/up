## [10.22.3](https://github.com/ivancarlosti/up/compare/v10.22.2...v10.22.3) (2026-12-29)


### Performance Improvements

* **status-history:** fold status runs in the database to speed up reports ([e5742cd](https://github.com/ivancarlosti/up/commit/e5742cd19ea73af2bc5af6bb91e712e3b2f768f0))

## [10.22.2](https://github.com/ivancarlosti/up/compare/v10.22.1...v10.22.2) (2026-12-29)


### Bug Fixes

* **status-history:** handle nullable heartbeat fields ([a329d1f](https://github.com/ivancarlosti/up/commit/a329d1fb65f68dd3545af32b07a16cf8088cec94))

## [10.22.1](https://github.com/ivancarlosti/up/compare/v10.22.0...v10.22.1) (2026-12-29)


### Performance Improvements

* **stats:** drop id tie-break from heartbeat queries to avoid filesort ([2c0218f](https://github.com/ivancarlosti/up/commit/2c0218f81dd65f17f1387428aa112a6a9b5067c8))

# [10.22.0](https://github.com/ivancarlosti/up/compare/v10.21.0...v10.22.0) (2026-12-29)


### Features

* **monitors:** add status history and printable report export ([de56271](https://github.com/ivancarlosti/up/commit/de5627127c2a2e7325c008e0296a6bf5a454f37e))

# [10.21.0](https://github.com/ivancarlosti/up/compare/v10.20.0...v10.21.0) (2026-12-26)


### Features

* **monitors:** support response header rules on HTTP monitors ([74e36f6](https://github.com/ivancarlosti/up/commit/74e36f68595a7715e725d1a435e216f7a622276f))

# [10.20.0](https://github.com/ivancarlosti/up/compare/v10.19.0...v10.20.0) (2026-12-23)


### Features

* **keyword-monitor:** add response header rules and explicit zero-redirect support ([9a42d10](https://github.com/ivancarlosti/up/commit/9a42d10e2880444234c0fbfa0751c7d2f79f52c7))

# [10.19.0](https://github.com/ivancarlosti/up/compare/v10.18.0...v10.19.0) (2026-12-23)


### Features

* **notifications:** add optional SMTP alert pooling ([cb31b22](https://github.com/ivancarlosti/up/commit/cb31b22dfa600409e6b8e74006e3da42d10619df))

# [10.18.0](https://github.com/ivancarlosti/up/compare/v10.17.0...v10.18.0) (2026-12-18)


### Features

* **systems:** add GPU usage chart to system detail view ([f498888](https://github.com/ivancarlosti/up/commit/f498888fd57cb1fadb27f4066ee535bda2f37c8c))

# [10.17.0](https://github.com/ivancarlosti/up/compare/v10.16.0...v10.17.0) (2026-12-18)


### Features

* **web:** add sortable uptime, health and update columns for containers ([c9b6d7a](https://github.com/ivancarlosti/up/commit/c9b6d7a45817cac82372024cfc008c767297b0d0))

# [10.16.0](https://github.com/ivancarlosti/up/compare/v10.15.1...v10.16.0) (2026-12-17)


### Features

* **notifications:** expose system links and format count rule alerts ([0b03b7c](https://github.com/ivancarlosti/up/commit/0b03b7c238a65edd3724ed9975f803a81d13b81d))

## [10.15.1](https://github.com/ivancarlosti/up/compare/v10.15.0...v10.15.1) (2026-12-17)

# [10.15.0](https://github.com/ivancarlosti/up/compare/v10.14.2...v10.15.0) (2026-12-14)


### Features

* **docker:** enable IPv6 on default Compose networks ([3a05a73](https://github.com/ivancarlosti/up/commit/3a05a734dda3164f4b9a69880f20abe18f97b639))

## [10.14.2](https://github.com/ivancarlosti/up/compare/v10.14.1...v10.14.2) (2026-12-09)


### Bug Fixes

* **deps:** move vue-i18n to 11.4.27 for the sanitizer advisories ([f329a75](https://github.com/ivancarlosti/up/commit/f329a75bb4279e3553b9bad422c5aed7b28c1c83)), closes [#9](https://github.com/ivancarlosti/up/issues/9)

## [10.14.1](https://github.com/ivancarlosti/up/compare/v10.14.0...v10.14.1) (2026-12-05)


### Bug Fixes

* **systems:** keep the agent KEY free of the trailing newline ([c4f11dc](https://github.com/ivancarlosti/up/commit/c4f11dc9a7d030d670bbbad041be191fd2b514c1))
* **systems:** use the copy icon on the rotated token button ([34454b7](https://github.com/ivancarlosti/up/commit/34454b7eb821e20458314eefda8ddc106b5b34df))

# [10.14.0](https://github.com/ivancarlosti/up/compare/v10.13.1...v10.14.0) (2026-12-05)


### Features

* **systems:** cap and cool down the agent endpoint ([77ae903](https://github.com/ivancarlosti/up/commit/77ae9030a1fa63f982bfdf3b71c182843d0d0cf8))
* **systems:** refuse unknown agent tokens before the upgrade ([034b6e2](https://github.com/ivancarlosti/up/commit/034b6e275c24d178a751b37ff95b42e799aaa638))


### Performance Improvements

* **systems:** bound the agent handshake ([2f339e3](https://github.com/ivancarlosti/up/commit/2f339e35c84e90efb34cdc3713d6f11bcd4e080b))

## [10.13.1](https://github.com/ivancarlosti/up/compare/v10.13.0...v10.13.1) (2026-12-05)


### Performance Improvements

* **sync:** stop the federated vote loop from rewriting peer_votes every tick ([88ed996](https://github.com/ivancarlosti/up/commit/88ed9964d1c24386fa237ae12359c419e7321c5e))

# [10.13.0](https://github.com/ivancarlosti/up/compare/v10.12.0...v10.13.0) (2026-12-04)


### Features

* **cluster:** learn federated membership from a peer's ping registry ([733a43f](https://github.com/ivancarlosti/up/commit/733a43f9cc72433c0467899b1b5275389efe5c97))

# [10.12.0](https://github.com/ivancarlosti/up/compare/v10.11.0...v10.12.0) (2026-12-04)


### Features

* **systems:** federate systems reads across the cluster and add chart readouts ([c726a2c](https://github.com/ivancarlosti/up/commit/c726a2cb8d2ecd81066b81479e5b4e517a501dad))

# [10.11.0](https://github.com/ivancarlosti/up/compare/v10.10.0...v10.11.0) (2026-12-04)


### Features

* **sync:** publish pre-federated configuration on boot and on demand ([dba3775](https://github.com/ivancarlosti/up/commit/dba3775754c5eab83037c94e745b8b73d13d8826))

# [10.10.0](https://github.com/ivancarlosti/up/compare/v10.9.2...v10.10.0) (2026-12-04)


### Features

* **cluster:** add API and UI to move the primary role ([392922f](https://github.com/ivancarlosti/up/commit/392922f0bb52f217960538133940fbab79fb7d3a))

## [10.9.2](https://github.com/ivancarlosti/up/compare/v10.9.1...v10.9.2) (2026-12-04)


### Performance Improvements

* **retention:** purge the hardware and lighthouse history in chunks ([526c773](https://github.com/ivancarlosti/up/commit/526c7732f51a93c4d43c1b21c1a9e45a76beff92))
* **systems:** delete the configuration at once and purge history in the background ([8a6a483](https://github.com/ivancarlosti/up/commit/8a6a4837b74aec2c8bd6c8da432e78174e16d19c))

## [10.9.1](https://github.com/ivancarlosti/up/compare/v10.9.0...v10.9.1) (2026-11-30)
