# FlowState Changelog

All notable changes to the FlowState project will be documented in this file.

## [1.42.0](https://github.com/baphled/FlowState/compare/v1.41.0...v1.42.0) (2026-12-12)

### Features

* **server:** show and set a session's budget on its page ([#691](https://github.com/baphled/FlowState/issues/691)) ([78a5b42](https://github.com/baphled/FlowState/commit/78a5b422e5bd046bf0618e664caa0a1bcb844133))
* **server:** steer a child session from its parent on the page ([#693](https://github.com/baphled/FlowState/issues/693)) ([ffd9948](https://github.com/baphled/FlowState/commit/ffd9948e2206ace2b9c5021afcf6bb047b763954))

### Bug Fixes

* **build:** keep make check targets off the caller's git index ([#690](https://github.com/baphled/FlowState/issues/690)) ([eaaf80e](https://github.com/baphled/FlowState/commit/eaaf80e9c8d04bb78cfd9ced74e892f447995dc7))

## [1.41.0](https://github.com/baphled/FlowState/compare/v1.40.0...v1.41.0) (2026-12-11)

### Features

* **app:** run a swarm as a durable job on its parent session ([#683](https://github.com/baphled/FlowState/issues/683)) ([3fcd47e](https://github.com/baphled/FlowState/commit/3fcd47e325977e947fb398f530feb1e83962164e))
* **server:** keep a run's command id when it is retried ([#682](https://github.com/baphled/FlowState/issues/682)) ([1cc3c74](https://github.com/baphled/FlowState/commit/1cc3c749e24ef3ed400221b114e77fc4e544b81a))
* **server:** start and cancel a swarm from the session page ([#686](https://github.com/baphled/FlowState/issues/686)) ([01eecd6](https://github.com/baphled/FlowState/commit/01eecd608bb349d4b5695f3de26a7d0a5141dd19))

## [1.40.0](https://github.com/baphled/FlowState/compare/v1.39.0...v1.40.0) (2026-12-11)

### Features

* **app:** run a follow-up message as a new turn of a session ([#678](https://github.com/baphled/FlowState/issues/678)) ([002b5d2](https://github.com/baphled/FlowState/commit/002b5d2f16ea1b6aa9efb11b45e4f3764ef1a596))
* **server:** send a follow-up message from the session page ([#680](https://github.com/baphled/FlowState/issues/680)) ([b4be623](https://github.com/baphled/FlowState/commit/b4be6231a62c06b71a29d24dc0589f1120df7f08))

### Bug Fixes

* **app:** cancel a session's live job when no job id is given ([#681](https://github.com/baphled/FlowState/issues/681)) ([6f62845](https://github.com/baphled/FlowState/commit/6f62845a0ecb14350a34a3a3652c734e398eb42c))
* **config:** accept evidence_type and plan in the reconcile policy ([#676](https://github.com/baphled/FlowState/issues/676)) ([dc4ed40](https://github.com/baphled/FlowState/commit/dc4ed40d49d7cc96fbd4159d1676d4d17a925a53))
* **security:** bump go to 1.26.12 for net/http advisories ([#677](https://github.com/baphled/FlowState/issues/677)) ([4c7584b](https://github.com/baphled/FlowState/commit/4c7584bda89b04047021b6f5d4f9fae361be3a4e))

## [1.39.0](https://github.com/baphled/FlowState/compare/v1.38.0...v1.39.0) (2026-12-10)

### Features

* **server:** show each child agent's current command ([#671](https://github.com/baphled/FlowState/issues/671)) ([b8d20a8](https://github.com/baphled/FlowState/commit/b8d20a813c55fc196f40eb12819a7661139829d7))

## [1.38.0](https://github.com/baphled/FlowState/compare/v1.37.0...v1.38.0) (2026-12-10)

### Features

* **server:** read a session's last events with a tail query ([#669](https://github.com/baphled/FlowState/issues/669)) ([3a156ae](https://github.com/baphled/FlowState/commit/3a156ae56bed96ff779c84b6d9585763808ab0ff))

## [1.37.0](https://github.com/baphled/FlowState/compare/v1.36.0...v1.37.0) (2026-12-10)

### Features

* **build:** gate the console on real-browser accessibility ([#668](https://github.com/baphled/FlowState/issues/668)) ([d2eb648](https://github.com/baphled/FlowState/commit/d2eb648e74d4f8bc43e3af09b7c7253e2e26f3eb))

## [1.36.0](https://github.com/baphled/FlowState/compare/v1.35.0...v1.36.0) (2026-12-10)

### Features

* **build:** add a nightly one-hour soak of the web console ([#664](https://github.com/baphled/FlowState/issues/664)) ([d155dfb](https://github.com/baphled/FlowState/commit/d155dfb9b3004c87cd12614cd7dc73944aa04836))
* **build:** make lcp and the frame budget hard perf gates ([#662](https://github.com/baphled/FlowState/issues/662)) ([b402ab2](https://github.com/baphled/FlowState/commit/b402ab2777db3fc36d9f980ac0429b6ef9958bdb))

## [1.35.0](https://github.com/baphled/FlowState/compare/v1.34.0...v1.35.0) (2026-12-10)

### Features

* **build:** build the release console once and verify its embed ([#661](https://github.com/baphled/FlowState/issues/661)) ([d85e286](https://github.com/baphled/FlowState/commit/d85e2869a9e4c423a315599178854abf68755c0f))

## [1.34.0](https://github.com/baphled/FlowState/compare/v1.33.0...v1.34.0) (2026-12-10)

### Features

* **build:** report where cold-load lcp time goes ([#659](https://github.com/baphled/FlowState/issues/659)) ([69d2612](https://github.com/baphled/FlowState/commit/69d26120a469e200e2b4e2d9722bc97730ee1d9c))
* **server:** serve the web console gzip-compressed ([#660](https://github.com/baphled/FlowState/issues/660)) ([d512eb0](https://github.com/baphled/FlowState/commit/d512eb03aa3a9353f17142c14a2c02f606b4a547))

## [1.33.0](https://github.com/baphled/FlowState/compare/v1.32.0...v1.33.0) (2026-12-10)

### Features

* **build:** make cumulative layout shift a hard perf gate ([#658](https://github.com/baphled/FlowState/issues/658)) ([74cb56a](https://github.com/baphled/FlowState/commit/74cb56a718a67336d787fb884f25cef88b71cf2d))

### Bug Fixes

* **build:** release the jobs store's aborted controllers and gate detached nodes ([#657](https://github.com/baphled/FlowState/issues/657)) ([383952e](https://github.com/baphled/FlowState/commit/383952eb01483248bc759ba5c5d49b2cf3faf202))

## [1.32.0](https://github.com/baphled/FlowState/compare/v1.31.0...v1.32.0) (2026-12-10)

### Features

* **build:** qualify 100,000 live events in a real browser ([#655](https://github.com/baphled/FlowState/issues/655)) ([c7dfa80](https://github.com/baphled/FlowState/commit/c7dfa805a39d1a4b8b11953987e902f120ced289))

### Bug Fixes

* **build:** batch event ring appends so a busy session keeps up ([#653](https://github.com/baphled/FlowState/issues/653)) ([a690a14](https://github.com/baphled/FlowState/commit/a690a148831430ad7d44b1507967f449db4b88f9))
* **build:** bound the timeline scroll port so it virtualises ([#654](https://github.com/baphled/FlowState/issues/654)) ([39f484d](https://github.com/baphled/FlowState/commit/39f484dfdce2b4a498e9672b8226ff413824f4ef))

## [1.31.0](https://github.com/baphled/FlowState/compare/v1.30.0...v1.31.0) (2026-12-10)

### Features

* **app:** record a crash after a follow-up user.message ([#642](https://github.com/baphled/FlowState/issues/642)) ([ba5cbbd](https://github.com/baphled/FlowState/commit/ba5cbbd53c113f76d2e2c3b7df514eaede3d56e2))
* **build:** qualify the console in a real browser ([#647](https://github.com/baphled/FlowState/issues/647)) ([760800c](https://github.com/baphled/FlowState/commit/760800c3245c160b8c42c6dcf6fceeade4407fbe))

## [1.30.0](https://github.com/baphled/FlowState/compare/v1.29.0...v1.30.0) (2026-12-09)

### Features

* **build:** drill from a session to its child agents ([#640](https://github.com/baphled/FlowState/issues/640)) ([87fc106](https://github.com/baphled/FlowState/commit/87fc1060876a5c5ab3af8a67b1fe0a415ed1da02))

### Bug Fixes

* **server:** guard the serve surface against browsers from other sites ([#641](https://github.com/baphled/FlowState/issues/641)) ([a1f9df0](https://github.com/baphled/FlowState/commit/a1f9df0239d99832368880b7553e507bde12355f))

## [1.29.0](https://github.com/baphled/FlowState/compare/v1.28.0...v1.29.0) (2026-12-09)

### Features

* **build:** send the user to sign-in when the api answers 401 ([#636](https://github.com/baphled/FlowState/issues/636)) ([f31d863](https://github.com/baphled/FlowState/commit/f31d863cc25f435cc0b8f2f9e97923885d787848))
* **build:** share one bearer helper and ignore a stale-token 401 ([#638](https://github.com/baphled/FlowState/issues/638)) ([0c9c675](https://github.com/baphled/FlowState/commit/0c9c6753549e5b7dd9cfe5e22cf2aa4392bdc711))

## [1.28.0](https://github.com/baphled/FlowState/compare/v1.27.0...v1.28.0) (2026-12-09)

### Features

* **build:** load the session detail with the signed-in token ([#634](https://github.com/baphled/FlowState/issues/634)) ([201f571](https://github.com/baphled/FlowState/commit/201f571828f66950ed7a2deeaf35c4023777248e))
* **build:** sign in to the console with the serve token ([#633](https://github.com/baphled/FlowState/issues/633)) ([de2d19c](https://github.com/baphled/FlowState/commit/de2d19c07dbf74d95975e5498d80f6b71ed3eb40))

### Bug Fixes

* **build:** shard make test into five bounded ginkgo runs ([#635](https://github.com/baphled/FlowState/issues/635)) ([0192091](https://github.com/baphled/FlowState/commit/01920912d3efcf1af3480a788be62c8e2234686d))

## [1.27.0](https://github.com/baphled/FlowState/compare/v1.26.0...v1.27.0) (2026-12-08)

### Features

* **app:** accept a durable job atomically under the serve-wide cap ([#621](https://github.com/baphled/FlowState/issues/621)) ([678cca1](https://github.com/baphled/FlowState/commit/678cca1e3756cdf92ee67d39dbffe9eafd3883ed))
* **app:** cancel a durable job and interrupt jobs on shutdown ([#622](https://github.com/baphled/FlowState/issues/622)) ([c5f4b04](https://github.com/baphled/FlowState/commit/c5f4b0437025eb5c42b4b6327bf23b349f2dc2bc))
* **app:** freeze the durable job command, status and error contract ([#619](https://github.com/baphled/FlowState/issues/619)) ([5a1b220](https://github.com/baphled/FlowState/commit/5a1b220470f2243b9b04ec812a7f29882af1b14a))
* **app:** leave a shutdown-interrupted delegated child recoverable ([#624](https://github.com/baphled/FlowState/issues/624)) ([1b7aabc](https://github.com/baphled/FlowState/commit/1b7aabcddc29bbe666eeb864922a6752a448f5a6))
* **app:** wire the durable job registry into flowstate serve ([#625](https://github.com/baphled/FlowState/issues/625)) ([7426d53](https://github.com/baphled/FlowState/commit/7426d530d5f58229b4c2418da378e88eb6cb4aad))
* **build:** run and cancel a durable job from the session page ([#632](https://github.com/baphled/FlowState/issues/632)) ([68c06ff](https://github.com/baphled/FlowState/commit/68c06ffcae14437348513f9dafd1307a49afe955))
* **build:** ship the web console inside the binary ([#630](https://github.com/baphled/FlowState/issues/630)) ([f892c43](https://github.com/baphled/FlowState/commit/f892c4328d3c457fce58a149aff31470805079c9))
* **server:** serve the durable job routes behind job ports ([#623](https://github.com/baphled/FlowState/issues/623)) ([925f2a2](https://github.com/baphled/FlowState/commit/925f2a2085b7f1b27e8d825ee40491cc7e777faf))
* **store:** reopen a completed session atomically with its event ([#629](https://github.com/baphled/FlowState/issues/629)) ([ee1c7cf](https://github.com/baphled/FlowState/commit/ee1c7cfc003bf04d7385521ec28588af1d71c8b5))

### Bug Fixes

* **build:** close http errors in the reconcile target ([#628](https://github.com/baphled/FlowState/issues/628)) ([618195e](https://github.com/baphled/FlowState/commit/618195e7f46383a5c842baf43d085418f68119f9))

## [1.26.0](https://github.com/baphled/FlowState/compare/v1.25.0...v1.26.0) (2026-12-05)

### Features

* **build:** create a session from the console ([#617](https://github.com/baphled/FlowState/issues/617)) ([9aacf1c](https://github.com/baphled/FlowState/commit/9aacf1ce7783b98d94246c22d3d7a3626c2b9ade))

## [1.25.0](https://github.com/baphled/FlowState/compare/v1.24.0...v1.25.0) (2026-12-05)

### Features

* **build:** add design tokens and the base button primitive ([#603](https://github.com/baphled/FlowState/issues/603)) ([1f6cf18](https://github.com/baphled/FlowState/commit/1f6cf18cd0eae53303edf4cdbccd304e76847906))
* **build:** add the session detail store ([#608](https://github.com/baphled/FlowState/issues/608)) ([37dea3e](https://github.com/baphled/FlowState/commit/37dea3e064e96f93352e4c2f09bea9cc1ae5de45))
* **build:** add the session doctor and close actions store ([#612](https://github.com/baphled/FlowState/issues/612)) ([b9e2573](https://github.com/baphled/FlowState/commit/b9e257314d0d26dc8256db239cc8e83ad582ed47))
* **build:** add the session doctor and close controls ([#614](https://github.com/baphled/FlowState/issues/614)) ([03fe61c](https://github.com/baphled/FlowState/commit/03fe61cc0b9c41420f550a1789eb732f6477f272))
* **build:** add the sessions list store with paging ([#605](https://github.com/baphled/FlowState/issues/605)) ([d145e9f](https://github.com/baphled/FlowState/commit/d145e9f2c8ecc9daf302c2f4f6ccebf76327c404))
* **build:** add the state view async-state container ([#604](https://github.com/baphled/FlowState/issues/604)) ([aa51c9c](https://github.com/baphled/FlowState/commit/aa51c9c157df64e23e091426e71a5f2007630357))
* **build:** compose the session page and route the console ([#615](https://github.com/baphled/FlowState/issues/615)) ([6cd63b2](https://github.com/baphled/FlowState/commit/6cd63b25228926f6d80a4e63391c38f435c5af1a))
* **build:** link the session list rows to their detail pages ([#616](https://github.com/baphled/FlowState/issues/616)) ([dd69cf4](https://github.com/baphled/FlowState/commit/dd69cf49ddec09805d429158d5668381d7dc85ed))
* **build:** make the web lint gate strict with prettier as formatter ([#607](https://github.com/baphled/FlowState/issues/607)) ([f49d10a](https://github.com/baphled/FlowState/commit/f49d10a912a52ac742a69afa0ae7f8324a89f4be))
* **build:** qualify the virtual timeline at the javascript level ([#601](https://github.com/baphled/FlowState/issues/601)) ([495063a](https://github.com/baphled/FlowState/commit/495063a8e54c2e5e64115f11cecd88b4d3573efc))
* **build:** render the event ring through a virtual timeline ([#600](https://github.com/baphled/FlowState/issues/600)) ([1a4e183](https://github.com/baphled/FlowState/commit/1a4e1835afcbd639fd91d8bfc5c550555ff225d4))
* **build:** render the session detail view ([#609](https://github.com/baphled/FlowState/issues/609)) ([23749b3](https://github.com/baphled/FlowState/commit/23749b353d459178080a098c6bcd5b85b3173d61))
* **build:** render the sessions list page ([#606](https://github.com/baphled/FlowState/issues/606)) ([b2789e5](https://github.com/baphled/FlowState/commit/b2789e5c0553e65ba5bd468a3f6de7f1b7e06629))
* **build:** stream a session's events into a live timeline ([#611](https://github.com/baphled/FlowState/issues/611)) ([86c99ae](https://github.com/baphled/FlowState/commit/86c99ae2caaec7c6e633c02b53296510c08b8686))
* **build:** stream session events into a bounded store with resume ([#599](https://github.com/baphled/FlowState/issues/599)) ([003dc07](https://github.com/baphled/FlowState/commit/003dc076398b4b92cd1f70fe595d3bdc1d5291c4))
* **tests:** add an axe-core accessibility assertion for component tests ([#602](https://github.com/baphled/FlowState/issues/602)) ([28284cb](https://github.com/baphled/FlowState/commit/28284cb0bea9c41598a076cdc449f2d7695a193d))

## [1.24.0](https://github.com/baphled/FlowState/compare/v1.23.0...v1.24.0) (2026-12-04)

### Features

* **build:** enforce a per-file vitest coverage floor on the web console ([#596](https://github.com/baphled/FlowState/issues/596)) ([a6e5196](https://github.com/baphled/FlowState/commit/a6e51966643accbdc3a35b00da2a1fcf976d40ce))
* **build:** parse the console event stream into typed frames ([#595](https://github.com/baphled/FlowState/issues/595)) ([940d2f9](https://github.com/baphled/FlowState/commit/940d2f94afa4b6eb8fa245c2eff85f2770eabad7))
* **lint:** require jsdoc docstrings on the web console's exports ([#598](https://github.com/baphled/FlowState/issues/598)) ([2c783a8](https://github.com/baphled/FlowState/commit/2c783a857f84646f074e25127f60c2451e043f82))
* **tests:** reject cheating assertions in the web test contract ([#597](https://github.com/baphled/FlowState/issues/597)) ([b60286a](https://github.com/baphled/FlowState/commit/b60286a847f52d9d1683e712eac26b400f202051))

## [1.23.0](https://github.com/baphled/FlowState/compare/v1.22.0...v1.23.0) (2026-12-04)

### Features

* **build:** drive the console e2e against the real binary with a fake provider ([#593](https://github.com/baphled/FlowState/issues/593)) ([ebfe01d](https://github.com/baphled/FlowState/commit/ebfe01dfe2721db59adf06a7d806d6c73a32b828))
* **build:** generate the web console schema client from the http contract ([#594](https://github.com/baphled/FlowState/issues/594)) ([bbd8258](https://github.com/baphled/FlowState/commit/bbd8258cd2170f74c42a10cecb319de324f0eefc))

## [1.22.0](https://github.com/baphled/FlowState/compare/v1.21.0...v1.22.0) (2026-12-04)

### Features

* **build:** budget the web console bundle and measure its vitals ([#592](https://github.com/baphled/FlowState/issues/592)) ([e888cbb](https://github.com/baphled/FlowState/commit/e888cbb744825515c268960969fa2360be480803))

### Bug Fixes

* **app:** free the failover test fake's parked goroutines ([#591](https://github.com/baphled/FlowState/issues/591)) ([ad0621e](https://github.com/baphled/FlowState/commit/ad0621e8bd3065140f137ef7425ea02306022ce9))

## [1.21.0](https://github.com/baphled/FlowState/compare/v1.20.0...v1.21.0) (2026-12-03)

### Features

* **build:** enable five defect linters with a tripwire ([#586](https://github.com/baphled/FlowState/issues/586)) ([4af6abe](https://github.com/baphled/FlowState/commit/4af6abe69f30d505afa5a868bb16f8fc17a1a439))
* **build:** enforce the web console test contract ([#587](https://github.com/baphled/FlowState/issues/587)) ([7941155](https://github.com/baphled/FlowState/commit/7941155496c85b985169d01da6fefd1916af316d))
* **build:** prove the defect linters fire with a probe ([#588](https://github.com/baphled/FlowState/issues/588)) ([9ec3d8f](https://github.com/baphled/FlowState/commit/9ec3d8f28773728a42632ca06f1a5955010cbd6c))
* **build:** spec the web console shell and router with shuffle ([#589](https://github.com/baphled/FlowState/issues/589)) ([d869ccd](https://github.com/baphled/FlowState/commit/d869ccda51224acd4f4cce4a1c9118b26eedeebc))
* **build:** test the web console with vitest ([#585](https://github.com/baphled/FlowState/issues/585)) ([25f5481](https://github.com/baphled/FlowState/commit/25f5481868e1efe79a6a0f548733ab3638fa0e2c))
* **provider:** close the anthropic and registry test leaks ([#590](https://github.com/baphled/FlowState/issues/590)) ([66f703f](https://github.com/baphled/FlowState/commit/66f703fe98eb318cf16c005bd73aa28a064b6db5))
* **provider:** guard adapter sends and prove no goroutine leaks ([#584](https://github.com/baphled/FlowState/issues/584)) ([d8949bd](https://github.com/baphled/FlowState/commit/d8949bd085ba77a46f0f53fd801f2b9bbc5e44fd))

## [1.20.0](https://github.com/baphled/FlowState/compare/v1.19.0...v1.20.0) (2026-12-03)

### Features

* **build:** lint and format the web console typescript and vue ([#582](https://github.com/baphled/FlowState/issues/582)) ([c508ef3](https://github.com/baphled/FlowState/commit/c508ef31b3c3518cfd316f84f733299051cebaf4))
* **build:** lint the web console javascript ([#581](https://github.com/baphled/FlowState/issues/581)) ([6b12169](https://github.com/baphled/FlowState/commit/6b12169ef7df2c6e840fe316f26d09dff2b6e8b1))
* **build:** route the web console shell with vue-router and pinia ([#580](https://github.com/baphled/FlowState/issues/580)) ([0794dff](https://github.com/baphled/FlowState/commit/0794dffd020c0bd2d68142f8f5c4d8481d4a510a))
* **build:** scaffold the vite web build and wire it into ci ([#578](https://github.com/baphled/FlowState/issues/578)) ([1b2c1c1](https://github.com/baphled/FlowState/commit/1b2c1c1c75949d22374fc71ee7e4a7e474960652))
* **build:** typecheck the web console with vue and typescript ([#579](https://github.com/baphled/FlowState/issues/579)) ([456500c](https://github.com/baphled/FlowState/commit/456500c24fffc90f672aed23846fd87b689dde9d))
* **server:** embed the web console under the reserved ui prefix ([#583](https://github.com/baphled/FlowState/issues/583)) ([cb3cc64](https://github.com/baphled/FlowState/commit/cb3cc648db1d086a9de7b57e4073d0b2f64d935b))

## [1.19.0](https://github.com/baphled/FlowState/compare/v1.18.0...v1.19.0) (2026-12-03)

### Features

* **build:** register internal/webui as a transport adapter package ([#571](https://github.com/baphled/FlowState/issues/571)) ([17bcc2a](https://github.com/baphled/FlowState/commit/17bcc2a31b40b15495c195130cdd4e4dbe5a712d))
* **server:** add resumable event-stream framing ([#573](https://github.com/baphled/FlowState/issues/573)) ([43a735b](https://github.com/baphled/FlowState/commit/43a735bdbb97947525df312f5368e2417501cc75))
* **server:** bound and filter the sessions route ([#577](https://github.com/baphled/FlowState/issues/577)) ([8f985cf](https://github.com/baphled/FlowState/commit/8f985cff82ea276731a9f54a74edfd1d43926cdf))
* **server:** bound the events route with a limit parameter ([#575](https://github.com/baphled/FlowState/issues/575)) ([cc360fc](https://github.com/baphled/FlowState/commit/cc360fc05e86709ad46521a6fc5f1b8288b91ee7))
* **server:** page the event log at the store and app ports ([#574](https://github.com/baphled/FlowState/issues/574)) ([a549c47](https://github.com/baphled/FlowState/commit/a549c47249e8ee7dfd4ff8d2009ace53bf7a6292))
* **server:** page the session list at the store and app ports ([#576](https://github.com/baphled/FlowState/issues/576)) ([1d8b131](https://github.com/baphled/FlowState/commit/1d8b1313506d47c2928d30e1d299fb3e23090eda))
* **server:** pin the http surface as a json schema with a drift spec ([#572](https://github.com/baphled/FlowState/issues/572)) ([77c7815](https://github.com/baphled/FlowState/commit/77c78152b8ab027ebe94581216faf4893e277b75))

## [1.18.0](https://github.com/baphled/FlowState/compare/v1.17.0...v1.18.0) (2026-12-02)

### Features

* **build:** bind a pushed commit to its packet through the record ([#567](https://github.com/baphled/FlowState/issues/567)) ([64a94c7](https://github.com/baphled/FlowState/commit/64a94c7e4700a5847d83a3d87849e1a7bf099351))
* **build:** gate every local push through the plan admission check ([#568](https://github.com/baphled/FlowState/issues/568)) ([b7e4c9f](https://github.com/baphled/FlowState/commit/b7e4c9f2f9148c07ddae184c0f6d38e474e749ae))
* **build:** let the admission runner publish the gate's own verdict ([#569](https://github.com/baphled/FlowState/issues/569)) ([70757f9](https://github.com/baphled/FlowState/commit/70757f9812e894f54de844947abc9bd585896da7))
* **build:** let the merge script verify the admission status's own tip ([#570](https://github.com/baphled/FlowState/issues/570)) ([644b63a](https://github.com/baphled/FlowState/commit/644b63a896270f236ac3388c09887cc70febf7d9))
* **build:** package the admission runner from the live trusted tip ([#565](https://github.com/baphled/FlowState/issues/565)) ([7887f0e](https://github.com/baphled/FlowState/commit/7887f0e21c8522541c68cc21d61a568c2ee81123))
* **build:** point the reconciliation gate at the signed activation record ([#566](https://github.com/baphled/FlowState/issues/566)) ([bd75e52](https://github.com/baphled/FlowState/commit/bd75e5251f99a075859262f24de88d5bea4d060e))
* **build:** run the admission gate only from the live trusted tip ([#564](https://github.com/baphled/FlowState/issues/564)) ([22cea32](https://github.com/baphled/FlowState/commit/22cea320be59fb7fc130e357cb9523bde89d3375))

## [1.17.0](https://github.com/baphled/FlowState/compare/v1.16.0...v1.17.0) (2026-12-02)

### Features

* **provider:** open the failover chain on session, serve and swarm ([#562](https://github.com/baphled/FlowState/issues/562)) ([1a64168](https://github.com/baphled/FlowState/commit/1a6416872f218da24269f99715ce8a4f599546df))
* **provider:** run swarm, serve and delegated children on the failover keys ([#559](https://github.com/baphled/FlowState/issues/559)) ([16fdbf4](https://github.com/baphled/FlowState/commit/16fdbf412bf5dd6e5f2702de2bc1244b95a72baf))
* **provider:** share failover cooldowns across runs through a state file ([#557](https://github.com/baphled/FlowState/issues/557)) ([897096c](https://github.com/baphled/FlowState/commit/897096c08be893976c398a32afbd073070220492))
* **session:** record provider failover events and show who served a run ([#558](https://github.com/baphled/FlowState/issues/558)) ([e16b271](https://github.com/baphled/FlowState/commit/e16b2710ae3aadff213f1cd73460afe4b64859c1))
* **session:** write compaction summaries on the serving candidate ([#561](https://github.com/baphled/FlowState/issues/561)) ([44e6777](https://github.com/baphled/FlowState/commit/44e6777d97b4b06c597b22c491426b746bef024f))

### Bug Fixes

* **server:** answer config_invalid with 400 and close failover follow-ups ([#560](https://github.com/baphled/FlowState/issues/560)) ([c80fb4e](https://github.com/baphled/FlowState/commit/c80fb4e98b0a725367697fc4a85438579c62855b))

## [1.16.0](https://github.com/baphled/FlowState/compare/v1.15.0...v1.16.0) (2026-12-02)

### Features

* **build:** add branch-protection payloads for the release tool ([#542](https://github.com/baphled/FlowState/issues/542)) ([9f327ee](https://github.com/baphled/FlowState/commit/9f327ee0ae01146a8e0354bb4153687c18677b7d))
* **build:** add release git helpers for the no-ff merge and push ([#544](https://github.com/baphled/FlowState/issues/544)) ([624a8bd](https://github.com/baphled/FlowState/commit/624a8bd6e6689ab2c50b1505e0f24205bb07c917))
* **build:** add the release command line, run wait and dry-run ([#547](https://github.com/baphled/FlowState/issues/547)) ([0b04c48](https://github.com/baphled/FlowState/commit/0b04c48d2dcc990f61364c9ed8a927b09712cbf9))
* **build:** add the release cut orchestration core ([#546](https://github.com/baphled/FlowState/issues/546)) ([e70d963](https://github.com/baphled/FlowState/commit/e70d963441d32760d14a1de80c2af8d3197c5882))
* **build:** add the release evidence record helper ([#543](https://github.com/baphled/FlowState/issues/543)) ([f866d15](https://github.com/baphled/FlowState/commit/f866d15c7ec1062947ee2c1f1d584abfccec2dee))
* **build:** add the release github transport adapter ([#545](https://github.com/baphled/FlowState/issues/545)) ([239c664](https://github.com/baphled/FlowState/commit/239c66403b1151fb6138134d24837bcf7da220dd))
* **build:** register the provider health package as an owned area ([#536](https://github.com/baphled/FlowState/issues/536)) ([76a3461](https://github.com/baphled/FlowState/commit/76a3461ce2a239588732e6ce5021cc34ec7df3c5))
* **build:** wire the release make targets and protect the release scripts ([#548](https://github.com/baphled/FlowState/issues/548)) ([fee6b38](https://github.com/baphled/FlowState/commit/fee6b3826b8e63f3b0d4aee5c4bd382b6eeb3373))
* **config:** validate failover keys and refuse them on every surface ([#541](https://github.com/baphled/FlowState/issues/541)) ([2318110](https://github.com/baphled/FlowState/commit/23181101e3357ca2cec1d621e69c0d994bca34a1))
* **provider:** classify provider errors with a typed failure ([#537](https://github.com/baphled/FlowState/issues/537)) ([a82c7c6](https://github.com/baphled/FlowState/commit/a82c7c6b257ea51af17fa10818743722833e13d7))
* **provider:** retry a failing provider through a failover decorator ([#554](https://github.com/baphled/FlowState/issues/554)) ([7fefcc7](https://github.com/baphled/FlowState/commit/7fefcc7ace930b5bb7fd95d5668dfaf990a6526a))
* **session:** accept provider failover events when loading history ([#539](https://github.com/baphled/FlowState/issues/539)) ([a5273c8](https://github.com/baphled/FlowState/commit/a5273c81bb5bb765a9ec2c1c65d00db6e583604b))

### Bug Fixes

* **build:** let a release skip contexts that only exist on pull requests ([#556](https://github.com/baphled/FlowState/issues/556)) ([ab69619](https://github.com/baphled/FlowState/commit/ab69619bae3aadf9503238a515f97f74b6109838))
* **build:** let make session-start run for a session with no packet ([#552](https://github.com/baphled/FlowState/issues/552)) ([7aa3298](https://github.com/baphled/FlowState/commit/7aa3298a10e6765b2f7a86c31fc627212f3ae7eb))
* **build:** verify dependencies against its own plan and honour commit-less approval ([#527](https://github.com/baphled/FlowState/issues/527)) ([56df691](https://github.com/baphled/FlowState/commit/56df6911a9b6c3c0930543868d92a831c59b8910))
* **ci:** run each spec once per test job and no tests in lint ([#551](https://github.com/baphled/FlowState/issues/551)) ([23a55bd](https://github.com/baphled/FlowState/commit/23a55bdce92411525d46a327702142727d702f75))
* **ci:** run every gate test suite on pull requests to next ([#549](https://github.com/baphled/FlowState/issues/549)) ([849dfac](https://github.com/baphled/FlowState/commit/849dfac9c60cb4e1e75865206577081ee14e0a92))
* **ci:** run the macos tests on pushes to next and nightly, not on pull requests ([#550](https://github.com/baphled/FlowState/issues/550)) ([eac9c19](https://github.com/baphled/FlowState/commit/eac9c19f2bbb9d99d139b4a062ddca4880c4e0f9))
* **provider:** fail a z.ai stream that ends without its terminator ([#538](https://github.com/baphled/FlowState/issues/538)) ([0c8466b](https://github.com/baphled/FlowState/commit/0c8466b182232fdf6be281cad1c3977e559b328f))
* **provider:** keep failover cooldowns consistent across stores and aliases ([#555](https://github.com/baphled/FlowState/issues/555)) ([ae40055](https://github.com/baphled/FlowState/commit/ae40055f22dc5aee30f2cb37340b716643e0f8ad))
* **tests:** stop a late-cancel spec context panicking after its store closes ([#535](https://github.com/baphled/FlowState/issues/535)) ([dc83d5a](https://github.com/baphled/FlowState/commit/dc83d5abf4c4af4226c3f396b90ee7347205bb3b))

## [1.15.0](https://github.com/baphled/FlowState/compare/v1.14.0...v1.15.0) (2026-11-30)

### Features

* **app:** define the skill_required terminal code ([#528](https://github.com/baphled/FlowState/issues/528)) ([35261c2](https://github.com/baphled/FlowState/commit/35261c238befc8ca135f6d6b41e9ebae664397c9))
* **app:** remind once and fail a session whose required skill stays unloaded ([#529](https://github.com/baphled/FlowState/issues/529)) ([33f5caf](https://github.com/baphled/FlowState/commit/33f5caf1afa2ddaced4a09f5e4a4ec39a872a1e8))
* **build:** add changed-path, tree and commit sources for reconciliation ([#510](https://github.com/baphled/FlowState/issues/510)) ([d268ff2](https://github.com/baphled/FlowState/commit/d268ff2bb1c6c469b63ab5fa5a976d0b219baf80))
* **build:** add the optional system one reconcile advisor ([#518](https://github.com/baphled/FlowState/issues/518)) ([2bdadf3](https://github.com/baphled/FlowState/commit/2bdadf3a0e48452e8036b5a66a33309e5a2c7b3e))
* **build:** add the reconcile drift classifier ([#514](https://github.com/baphled/FlowState/issues/514)) ([e1e1b4e](https://github.com/baphled/FlowState/commit/e1e1b4e909b0fa470cd00f12d8e66c1314e49a78))
* **build:** add the reconciliation gate entry point and make targets ([#523](https://github.com/baphled/FlowState/issues/523)) ([95adbc6](https://github.com/baphled/FlowState/commit/95adbc60308db09af17248c713a2f65ec813e8ce))
* **build:** add the release candidate, version and artefact checks ([#517](https://github.com/baphled/FlowState/issues/517)) ([0852cdd](https://github.com/baphled/FlowState/commit/0852cdd8a5fb975522e69658106e5bffb8051739))
* **build:** add the scope, dependency and duplicate-work checks ([#519](https://github.com/baphled/FlowState/issues/519)) ([8eeaf9e](https://github.com/baphled/FlowState/commit/8eeaf9ecddf1df3dda65580f82b0c7e71347b41b))
* **build:** add the work-packet record and approval receipt shapes ([#515](https://github.com/baphled/FlowState/issues/515)) ([70f84ef](https://github.com/baphled/FlowState/commit/70f84ef5656e9a4e34bdf7823fd1b71d607d1d94))
* **build:** commit the plan-approval public key to the reconcile configuration ([#521](https://github.com/baphled/FlowState/issues/521)) ([da13ba5](https://github.com/baphled/FlowState/commit/da13ba5033dedc9a0c199900481b12ba0e43f463))
* **build:** verify plan-approval signatures and bind them to the packet ([#516](https://github.com/baphled/FlowState/issues/516)) ([ca72a32](https://github.com/baphled/FlowState/commit/ca72a320b0589df95a129f3a24ceebd40c888bc3))
* **config:** add the skills flags, scope and settings keys ([#507](https://github.com/baphled/FlowState/issues/507)) ([5a7bd84](https://github.com/baphled/FlowState/commit/5a7bd8446beaed66d41a9a2e58c0b6aca704d972))
* **tools:** add the skill.load tool and the skill.loaded event ([#520](https://github.com/baphled/FlowState/issues/520)) ([1cde9c4](https://github.com/baphled/FlowState/commit/1cde9c4450cb8df197362effa40c384bcdad50b8))
* **tools:** bind a swarm packet's required skills to its child ([#531](https://github.com/baphled/FlowState/issues/531)) ([89b4dc5](https://github.com/baphled/FlowState/commit/89b4dc50deeb35b3d263bcde36bcaf3a8830b37e))
* **tools:** gate a session on the skills its profile requires ([#526](https://github.com/baphled/FlowState/issues/526)) ([759f8f2](https://github.com/baphled/FlowState/commit/759f8f21d5f2baca37c13df011c33992a2dfb742))
* **tools:** load the skills a swarm run offers ([#524](https://github.com/baphled/FlowState/issues/524)) ([f374631](https://github.com/baphled/FlowState/commit/f3746311520e3ee1703c2f16f1416b59157fa932))
* **tools:** offer a profile's skills and list them in the prompt ([#522](https://github.com/baphled/FlowState/issues/522)) ([c204f81](https://github.com/baphled/FlowState/commit/c204f810b00a6f3a2bbd8f6b5c02bccee246841d))
* **tools:** read the skills again each turn and gate the coordinator ([#530](https://github.com/baphled/FlowState/issues/530)) ([cc958a9](https://github.com/baphled/FlowState/commit/cc958a93bc9d1bdd51c5b3c9fad00252eb27a0bc))

### Bug Fixes

* **build:** take the record reference grammar from its own module ([#525](https://github.com/baphled/FlowState/issues/525)) ([0968f39](https://github.com/baphled/FlowState/commit/0968f393eaae604acefcac91fd1118585719e47b))

## [1.14.0](https://github.com/baphled/FlowState/compare/v1.13.0...v1.14.0) (2026-11-30)

### Features

* **app:** carry the root hook set to children and swarm packet children ([#491](https://github.com/baphled/FlowState/issues/491)) ([fd563ad](https://github.com/baphled/FlowState/commit/fd563ad149e907a29e3ac892db86e4b86a1311b2))
* **app:** load and validate hook files without running them ([#488](https://github.com/baphled/FlowState/issues/488)) ([3767fd5](https://github.com/baphled/FlowState/commit/3767fd5006b694d119b85126b35d5c9322df92e3))
* **build:** add the reconcile config loader and live target resolver ([#501](https://github.com/baphled/FlowState/issues/501)) ([bd20356](https://github.com/baphled/FlowState/commit/bd203566cb4ed616a276d6d5bb993d7920dc2d3a))
* **build:** add the reconcile gate configuration keys ([#505](https://github.com/baphled/FlowState/issues/505)) ([4ab3b40](https://github.com/baphled/FlowState/commit/4ab3b40259c1e88d98195d01867fbb055e8fac4a))
* **build:** add the reconcile path grammar and glob matcher ([#509](https://github.com/baphled/FlowState/issues/509)) ([68dad19](https://github.com/baphled/FlowState/commit/68dad19796c53210b816be738cc1d514d42f504b))
* **build:** add the reconciliation evidence record ([#506](https://github.com/baphled/FlowState/issues/506)) ([d60a2fb](https://github.com/baphled/FlowState/commit/d60a2fb374317d359f13453ce1c018ed214d6c50))
* **build:** add the release disposition validator ([#511](https://github.com/baphled/FlowState/issues/511)) ([c006a52](https://github.com/baphled/FlowState/commit/c006a52fccc9f6698eaf54525e85431f377c8793))
* **build:** read live dropbox bytes and verify admission read evidence ([#512](https://github.com/baphled/FlowState/issues/512)) ([dca8909](https://github.com/baphled/FlowState/commit/dca89090bcdcdb889600a531e48753784dbf9bee))
* **build:** register the skill package as an owned area ([#496](https://github.com/baphled/FlowState/issues/496)) ([49f2a52](https://github.com/baphled/FlowState/commit/49f2a52921a9529b03c5783a9f92b5aa0ac0114f))
* **session:** add the hook_refused and hook_stop error codes ([#490](https://github.com/baphled/FlowState/issues/490)) ([0181cbf](https://github.com/baphled/FlowState/commit/0181cbf67b99f65049f658c410a10e66bc18fa5d))
* **session:** add the transform phase and tool.after hooks ([#498](https://github.com/baphled/FlowState/issues/498)) ([0414d42](https://github.com/baphled/FlowState/commit/0414d423843aec98b52d27f4f43903de0f231d45))
* **session:** classify a truncated child, map output_truncated to http 409 ([#486](https://github.com/baphled/FlowState/issues/486)) ([1000da0](https://github.com/baphled/FlowState/commit/1000da0f917ce6dd335c23151fb28ecfecd090cd))
* **session:** fire tool.before hooks as a gate in the tool loop ([#494](https://github.com/baphled/FlowState/issues/494)) ([d2d75d2](https://github.com/baphled/FlowState/commit/d2d75d2e741c444bed10320bd831d05f21c43bd2))
* **session:** fire turn.after hooks and let one stop the run ([#499](https://github.com/baphled/FlowState/issues/499)) ([0f96e26](https://github.com/baphled/FlowState/commit/0f96e26611a15a203f7e812f947109247be27b69))
* **session:** fire user.prompt and session hooks on a root run ([#497](https://github.com/baphled/FlowState/issues/497)) ([59b8767](https://github.com/baphled/FlowState/commit/59b8767d1e42eb49feddfc047bd46afc66bbb00f))
* **session:** load and validate agent skills directories and list them ([#500](https://github.com/baphled/FlowState/issues/500)) ([057fc8e](https://github.com/baphled/FlowState/commit/057fc8e8224db69021f6fc0047a4aeea1129b1ec))
* **session:** parse --hooks and carry the scope to the run requests ([#493](https://github.com/baphled/FlowState/issues/493)) ([bf1cfd8](https://github.com/baphled/FlowState/commit/bf1cfd81c473fb8e449c2db6cc27f5c1068db76e))
* **session:** report the hooks in session doctor and its http twin ([#504](https://github.com/baphled/FlowState/issues/504)) ([f6234d1](https://github.com/baphled/FlowState/commit/f6234d1dc6d1fa7abe69d04eb094dce18914025e))
* **session:** retry a turn cut off by the output cap once, then fail it ([#485](https://github.com/baphled/FlowState/issues/485)) ([bc84d60](https://github.com/baphled/FlowState/commit/bc84d60a1af658428e4b83a8d1c63f8a2f4b9cc7))
* **tools:** protect the hook directories in every file-tool registry ([#503](https://github.com/baphled/FlowState/issues/503)) ([6932c95](https://github.com/baphled/FlowState/commit/6932c953557903dd784b496d84e5e54116ff259f))
* **tools:** refuse file writes into hook directories by identity ([#492](https://github.com/baphled/FlowState/issues/492)) ([6ace4f8](https://github.com/baphled/FlowState/commit/6ace4f84e9133dd760b8de34bb618c40536257ad))
* **tools:** run a command hook with caps, a process group and a scrubbed env ([#489](https://github.com/baphled/FlowState/issues/489)) ([0b323e6](https://github.com/baphled/FlowState/commit/0b323e6f1dd762370dbd8234e6425f2bbe7e94e6))

### Bug Fixes

* **app:** project a hook denial identically in replay and compaction ([#487](https://github.com/baphled/FlowState/issues/487)) ([0ae89ec](https://github.com/baphled/FlowState/commit/0ae89ec06bf85b31cb0e26a6c0699c1ea68f6ebf))
* **provider:** drop a tool call cut off by the output cap instead of failing ([#484](https://github.com/baphled/FlowState/issues/484)) ([b6aedc0](https://github.com/baphled/FlowState/commit/b6aedc0465b1b0bcd0332bcc91561814368cb0be))

## [1.13.0](https://github.com/baphled/FlowState/compare/v1.12.0...v1.13.0) (2026-11-30)

### Features

* **session:** add session unlock for a lease that cannot be judged ([#472](https://github.com/baphled/FlowState/issues/472)) ([0cab05a](https://github.com/baphled/FlowState/commit/0cab05ad9fa0e827e12be5446a053ab475108e9d))
* **session:** add the store and app side of session unlock ([#469](https://github.com/baphled/FlowState/issues/469)) ([956809b](https://github.com/baphled/FlowState/commit/956809b766c658a6a3efb0117a8911de3d9d6b9e))
* **session:** default the output cap from the model table, not 8192 ([#483](https://github.com/baphled/FlowState/issues/483)) ([9dfddbb](https://github.com/baphled/FlowState/commit/9dfddbb6547b3d0b630ebbcc50f290ef93a5c8bb))
* **session:** give the swarm coordinator and delegated runs judged leases ([#474](https://github.com/baphled/FlowState/issues/474)) ([77d8017](https://github.com/baphled/FlowState/commit/77d801744238eddb7c3e35c0c2f5f2068951b7d6))
* **session:** let the exec loop run under a lease handle it was given ([#470](https://github.com/baphled/FlowState/issues/470)) ([d46280e](https://github.com/baphled/FlowState/commit/d46280e9e6aff8550205473775e82d04b00a0d79))
* **session:** make session run and serve take the judged run lease ([#473](https://github.com/baphled/FlowState/issues/473)) ([82d2b5b](https://github.com/baphled/FlowState/commit/82d2b5b4dd0051ce5297b8b8443c0d32ef0db7d8))
* **session:** map a refused session lease to session_busy, http 409, exit 9 ([#477](https://github.com/baphled/FlowState/issues/477)) ([473fe29](https://github.com/baphled/FlowState/commit/473fe2947b4d3dd87f0098daa7d90913c0b94cd4))
* **session:** put tool run and session compact under judged leases ([#475](https://github.com/baphled/FlowState/issues/475)) ([75d996d](https://github.com/baphled/FlowState/commit/75d996dfe3213964b8ad62e295d943c7cf1a4b0b))
* **session:** require a lease handle in the exec loop ([#476](https://github.com/baphled/FlowState/issues/476)) ([f1e7367](https://github.com/baphled/FlowState/commit/f1e7367754685fb7833ddfbe974f4fcfe83cffae))
* **store:** add a judged run lease acquire for session leases ([#468](https://github.com/baphled/FlowState/issues/468)) ([04f1fdb](https://github.com/baphled/FlowState/commit/04f1fdbc5d56044d7e2068353a1a7f7ffe5b8e8e))
* **store:** add schema v10 and the lease liveness columns ([#464](https://github.com/baphled/FlowState/issues/464)) ([0b0bd48](https://github.com/baphled/FlowState/commit/0b0bd48c0afc19a2d823ed46dafac0e3d683d01d))
* **store:** add the lock primitive for lease liveness ([#466](https://github.com/baphled/FlowState/issues/466)) ([aafa211](https://github.com/baphled/FlowState/commit/aafa211cd2ca6be823bfc50c46b0bf8ff0ffbccd))
* **store:** add the machine identity for lease liveness ([#465](https://github.com/baphled/FlowState/issues/465)) ([9b36f4f](https://github.com/baphled/FlowState/commit/9b36f4f21baa302507b8e40037f9d2df602cc175))

### Bug Fixes

* **app:** compare a tool call's arguments by meaning, not by bytes ([#480](https://github.com/baphled/FlowState/issues/480)) ([18b6686](https://github.com/baphled/FlowState/commit/18b6686f482ed126dfbd3c0db29b27b63601b242))
* **tools:** confine file tools correctly when the workdir is relative ([#467](https://github.com/baphled/FlowState/issues/467)) ([dce57ef](https://github.com/baphled/FlowState/commit/dce57ef65ebd573d51a89f635f540af5cba19d63))
* **tools:** pass harmless toolchain variables to exec.run children ([#481](https://github.com/baphled/FlowState/issues/481)) ([a302e7d](https://github.com/baphled/FlowState/commit/a302e7d062a4790f75258da31fa67b36274ae503))
* **tools:** refuse a write through a dangling symlink that leaves the workdir ([#471](https://github.com/baphled/FlowState/issues/471)) ([7881d4f](https://github.com/baphled/FlowState/commit/7881d4fc9ee2133bb8e886434a9bacf55091395f))

## [1.12.0](https://github.com/baphled/FlowState/compare/v1.11.0...v1.12.0) (2026-11-30)

### Features

* **app:** add the context.compacted event and rebuild a session from it ([#455](https://github.com/baphled/FlowState/issues/455)) ([2e1cdea](https://github.com/baphled/FlowState/commit/2e1cdeaad00f8920312c85a781e122258cb91879))
* **config:** add the context window source and a doctor warning for it ([#456](https://github.com/baphled/FlowState/issues/456)) ([6673c60](https://github.com/baphled/FlowState/commit/6673c60c85e6a8f39a371ec5e143ab64950dc76e))
* **provider:** classify context overflow and compact and retry once ([#462](https://github.com/baphled/FlowState/issues/462)) ([0a6784d](https://github.com/baphled/FlowState/commit/0a6784d9f9ca9fb9fb0acb503b5248c136db1df6))
* **server:** report compactions and the context window over http doctor ([#463](https://github.com/baphled/FlowState/issues/463)) ([1d58ef2](https://github.com/baphled/FlowState/commit/1d58ef27d354ab4253026ed16e631d75d774bc35))
* **session:** add session compact to summarise a long session by hand ([#458](https://github.com/baphled/FlowState/issues/458)) ([b8b7086](https://github.com/baphled/FlowState/commit/b8b7086ec5fcd38c9cebbae6ac2c079adddf5953))
* **session:** add the cut chooser and the summariser for compaction ([#457](https://github.com/baphled/FlowState/issues/457)) ([dffff45](https://github.com/baphled/FlowState/commit/dffff453ffcfa1fc388c16148d7514275fd96794))
* **session:** apply the compaction settings to a swarm and its coordinator ([#461](https://github.com/baphled/FlowState/issues/461)) ([bc779f2](https://github.com/baphled/FlowState/commit/bc779f2175bc95ccf19f679a5b720957a99f1077))
* **session:** compact a tool-loop session automatically near the window ([#459](https://github.com/baphled/FlowState/issues/459)) ([04bf4ff](https://github.com/baphled/FlowState/commit/04bf4ffeef4c3d68d35559818038635782383c0a))

## [1.11.0](https://github.com/baphled/FlowState/compare/v1.10.0...v1.11.0) (2026-11-30)

### Features

* **app:** add --max-turns and raise the default turn limit to 25 ([#442](https://github.com/baphled/FlowState/issues/442)) ([3e198d6](https://github.com/baphled/FlowState/commit/3e198d647d9627e597bf5702dacec5246fb2748f))
* **app:** add a delegates allowlist to the agent profile ([#448](https://github.com/baphled/FlowState/issues/448)) ([1b39cad](https://github.com/baphled/FlowState/commit/1b39cad0e6be6eca25b5a931e759de9ca8858b77))
* **app:** add the coordinator and role fields to the swarm manifest ([#446](https://github.com/baphled/FlowState/issues/446)) ([fdad587](https://github.com/baphled/FlowState/commit/fdad587a7843e0c2f3e333007c0e6ddd1334e82c))
* **app:** add the delegate tool and the agents flag to session run ([#436](https://github.com/baphled/FlowState/issues/436)) ([4863ea7](https://github.com/baphled/FlowState/commit/4863ea7f287cde8929fa228deeaf4e78642d756a))
* **app:** answer a crashed delegate call and clear a killed runner lease ([#444](https://github.com/baphled/FlowState/issues/444)) ([744ff85](https://github.com/baphled/FlowState/commit/744ff8596da0620f9c38dadf8cdd52b20b4c8830))
* **app:** execute a swarm through a coordinator that delegates ([#450](https://github.com/baphled/FlowState/issues/450)) ([0facd09](https://github.com/baphled/FlowState/commit/0facd09aadf125fc0eac2013078b2ec874a4eb6b))
* **app:** let a delegated child delegate, to a bounded depth ([#445](https://github.com/baphled/FlowState/issues/445)) ([60a1dc7](https://github.com/baphled/FlowState/commit/60a1dc70d7dcf93667cde57d3c625e410cf77975))
* **app:** record provider usage per turn and report it in doctor ([#449](https://github.com/baphled/FlowState/issues/449)) ([9202a45](https://github.com/baphled/FlowState/commit/9202a4500a004da51adca29a8923a707c9735257))
* **app:** resume an interrupted child and answer a crashed delegate call ([#443](https://github.com/baphled/FlowState/issues/443)) ([fa26d1c](https://github.com/baphled/FlowState/commit/fa26d1c5c578fbd86a498a18bcb0c6bda645e178))
* **app:** run a delegated child through the tool loop ([#434](https://github.com/baphled/FlowState/issues/434)) ([3f2f50c](https://github.com/baphled/FlowState/commit/3f2f50c03cb9b00ba8d612bb51182cbf1fcd616b))
* **app:** run a swarm through a coordinator with swarm run --execute ([#454](https://github.com/baphled/FlowState/issues/454)) ([9fbdada](https://github.com/baphled/FlowState/commit/9fbdadad4d16b15829d370631ec3f9439b287a48))
* **app:** run up to eight delegated children, four at a time ([#438](https://github.com/baphled/FlowState/issues/438)) ([0103a2c](https://github.com/baphled/FlowState/commit/0103a2c878ca550494d038dd66b8da8b44cc8aaf))
* **provider:** report the token usage of a provider turn ([#447](https://github.com/baphled/FlowState/issues/447)) ([3b0ebd9](https://github.com/baphled/FlowState/commit/3b0ebd927e2e30e53228f6076859d6b982ef645d))

### Bug Fixes

* **app:** bound and settle the delegation edges the reviews deferred ([#437](https://github.com/baphled/FlowState/issues/437)) ([2d220a2](https://github.com/baphled/FlowState/commit/2d220a2ae54a626e002c067376ecca96a17d36b6))
* **app:** fail a run that reaches its turn limit still asking for tools ([#439](https://github.com/baphled/FlowState/issues/439)) ([b43e0b9](https://github.com/baphled/FlowState/commit/b43e0b90cb1a814a30fc5eda28989a570c2dbb0b))
* **app:** rebuild a resumed run's history in the shape the loop sent ([#453](https://github.com/baphled/FlowState/issues/453)) ([569aa8e](https://github.com/baphled/FlowState/commit/569aa8e6026048b9326c2304fdd52430b06228d9))

## [1.10.0](https://github.com/baphled/FlowState/compare/v1.9.1...v1.10.0) (2026-11-30)

### Features

* **app:** add agent profiles and the agents commands ([#432](https://github.com/baphled/FlowState/issues/432)) ([1411a51](https://github.com/baphled/FlowState/commit/1411a510a6271854b05b7d46c94abf2b6a28541b))
* **provider:** send structured tools on the anthropic api key route ([#430](https://github.com/baphled/FlowState/issues/430)) ([c26a0e7](https://github.com/baphled/FlowState/commit/c26a0e77d1d5fda3c049d4dc4672bdb4acfd3e55))
* **store:** add store info for the driver and database identity ([#428](https://github.com/baphled/FlowState/issues/428)) ([b0864bf](https://github.com/baphled/FlowState/commit/b0864bf76ca3a1927f40ecd07f586f6611821be4))

### Bug Fixes

* **app:** make agent profiles strict and refuse shadowing ([#433](https://github.com/baphled/FlowState/issues/433)) ([4453e51](https://github.com/baphled/FlowState/commit/4453e5183ace7d4d33de01f14069a9f942cef408))
* **session:** keep the configured allowlist when only a workdir is given ([#422](https://github.com/baphled/FlowState/issues/422)) ([e8871de](https://github.com/baphled/FlowState/commit/e8871de52b8bd258e5545538dfb230fa40ef0603))
* **session:** write terminal-safe json from the command line ([#435](https://github.com/baphled/FlowState/issues/435)) ([06daa54](https://github.com/baphled/FlowState/commit/06daa548cfd1c60a4a24045b65ba53abe1bf95c9))
* **store:** add the foreign keys to existing databases ([#426](https://github.com/baphled/FlowState/issues/426)) ([5dd420d](https://github.com/baphled/FlowState/commit/5dd420dedfef7d73782d67fc0cb2f0ebb174d0bd))
* **store:** declare the store's references as foreign keys ([#421](https://github.com/baphled/FlowState/issues/421)) ([eb88ecc](https://github.com/baphled/FlowState/commit/eb88ecc3002f6b39ae2f2febd5929894f3184531))
* **store:** finish the foreign key upgrade follow-ups ([#427](https://github.com/baphled/FlowState/issues/427)) ([cd64783](https://github.com/baphled/FlowState/commit/cd6478335bcc3e20d2582794d7dce8efebd93271))
* **store:** refuse to open a database holding orphan rows ([#425](https://github.com/baphled/FlowState/issues/425)) ([fe7b1b8](https://github.com/baphled/FlowState/commit/fe7b1b85489672b40b604a888189a3134ff47eec))

## [1.9.1](https://github.com/baphled/FlowState/compare/v1.9.0...v1.9.1) (2026-11-22)

### Bug Fixes

* **ci:** judge a pull request by the base's contract checkers ([#412](https://github.com/baphled/FlowState/issues/412)) ([e8c361a](https://github.com/baphled/FlowState/commit/e8c361a084018ddb9f922a54289a692be0770f38))
* **engine:** carry a settle failure as a typed error ([#414](https://github.com/baphled/FlowState/issues/414)) ([29dc86c](https://github.com/baphled/FlowState/commit/29dc86c070d36f82b12396f71af0e84176d08687))
* **engine:** name every child whose reservation failed to settle ([#416](https://github.com/baphled/FlowState/issues/416)) ([b85c838](https://github.com/baphled/FlowState/commit/b85c83807243c2c16e2630ca108d5c9026086aa6))
* **engine:** print a settle failure on run and keep deadlines distinct ([#413](https://github.com/baphled/FlowState/issues/413)) ([b9591d8](https://github.com/baphled/FlowState/commit/b9591d84720c57eb264f6c166de0a90778e99aa2))
* **engine:** settle reservations and children when a run does not complete ([#407](https://github.com/baphled/FlowState/issues/407)) ([e236f5e](https://github.com/baphled/FlowState/commit/e236f5e99f222b9f4afd6b78f5b622826fa077ef))
* **store:** reject a steering drain for another session ([#404](https://github.com/baphled/FlowState/issues/404)) ([3924e81](https://github.com/baphled/FlowState/commit/3924e81c2d3dd7fe2b884595edf2b4d40e80d4a5))
* **workflow:** report what a one-shot admission run actually published ([#409](https://github.com/baphled/FlowState/issues/409)) ([dcb7031](https://github.com/baphled/FlowState/commit/dcb7031dd54f078bc828dd8bb23b84e4fd74d730))

### Code Refactoring

* **engine:** give the member receipt write the caller's context ([#417](https://github.com/baphled/FlowState/issues/417)) ([799ff11](https://github.com/baphled/FlowState/commit/799ff11a9f8fbda1304b934dfe0fd0b3b2ae84a2))
* **store:** add the swarm receipt tables to the store ([#408](https://github.com/baphled/FlowState/issues/408)) ([4b95ba9](https://github.com/baphled/FlowState/commit/4b95ba92a4a52d0d081910a54ceb53dc20719123))
* **store:** open the receipts database through the store ([#415](https://github.com/baphled/FlowState/issues/415)) ([feb8cc0](https://github.com/baphled/FlowState/commit/feb8cc028d853ad7e119a73057f10b16d1b7c8ce))
* **store:** remove the storage package's unused canonical helpers ([#406](https://github.com/baphled/FlowState/issues/406)) ([257d171](https://github.com/baphled/FlowState/commit/257d171f1af30136f4926087c66fb95e9bf6514c))
* **store:** switch the swarm receipt callers to the store ([#411](https://github.com/baphled/FlowState/issues/411)) ([6b94aa0](https://github.com/baphled/FlowState/commit/6b94aa04f674a0c2744bc3249940d2fda78f6f5a))

## [1.9.0](https://github.com/baphled/FlowState/compare/v1.8.1...v1.9.0) (2026-11-22)

### Features

* **config:** take provider settings from the environment only ([#385](https://github.com/baphled/FlowState/issues/385)) ([ef8084c](https://github.com/baphled/FlowState/commit/ef8084cc0227393a796ef6f5415092c3b16f5bac))

### Bug Fixes

* **engine:** cancel the unfinished children of a cancelled swarm run ([#402](https://github.com/baphled/FlowState/issues/402)) ([dae9321](https://github.com/baphled/FlowState/commit/dae9321201d0543d1eb1bec0fc2c0923b29f6ccc))
* **engine:** stop a cancelled gate gracefully before killing it ([#396](https://github.com/baphled/FlowState/issues/396)) ([5890451](https://github.com/baphled/FlowState/commit/58904515c8c58e4a6f3158520f9056e98919d304))
* **server:** record why the run route cancelled a run ([#390](https://github.com/baphled/FlowState/issues/390)) ([03d5916](https://github.com/baphled/FlowState/commit/03d5916459dcf7cbfee7726f8ea92b349da6bca9))
* **server:** say that a session is cancelled when its settle failed ([#397](https://github.com/baphled/FlowState/issues/397)) ([e2fac89](https://github.com/baphled/FlowState/commit/e2fac89c2a3c3b6f6e7a2568f4d99b2a32716938))
* **session:** record which signal cancelled a run ([#384](https://github.com/baphled/FlowState/issues/384)) ([e561ade](https://github.com/baphled/FlowState/commit/e561ade83a10feb2d21d83d463890421a6400777))
* **store:** give an event append a definite outcome under cancellation ([#393](https://github.com/baphled/FlowState/issues/393)) ([359c609](https://github.com/baphled/FlowState/commit/359c609ca2e24960effce1ce21624ee6c22402ed))
* **store:** keep the writer in step when a steering drain rolls back ([#394](https://github.com/baphled/FlowState/issues/394)) ([514ccbd](https://github.com/baphled/FlowState/commit/514ccbd20d753d7a0b63fac593f95f3a48e5a387))
* **store:** record the child sessions a swarm run created ([#395](https://github.com/baphled/FlowState/issues/395)) ([d35e005](https://github.com/baphled/FlowState/commit/d35e005e177060fc73cc82c6a5f2dfe3138fd752))
* **workflow:** cap admission statuses and give a missing check a deadline ([#387](https://github.com/baphled/FlowState/issues/387)) ([24969bd](https://github.com/baphled/FlowState/commit/24969bd5ba0722ef6bc339dc95cabfb678eeee13))
* **workflow:** fail a misspelled review line instead of waiting for one ([#399](https://github.com/baphled/FlowState/issues/399)) ([f2103b5](https://github.com/baphled/FlowState/commit/f2103b5d6d91c300f4581edd14eff146962c5dba))
* **workflow:** reject non-regular files in the admission publisher ([#386](https://github.com/baphled/FlowState/issues/386)) ([b947973](https://github.com/baphled/FlowState/commit/b947973a49b464d9db1ae8acde2fbc20c9e27992))

### Code Refactoring

* **store:** index receipts through the orm store ([#398](https://github.com/baphled/FlowState/issues/398)) ([fc79d88](https://github.com/baphled/FlowState/commit/fc79d880aa59b8a610ab18a2c400f78167c1a703))
* **store:** remove the unused legacy event writer ([#392](https://github.com/baphled/FlowState/issues/392)) ([37fea78](https://github.com/baphled/FlowState/commit/37fea78cc3eafe12d81039f9a83879aae021beea))

## [1.8.1](https://github.com/baphled/FlowState/compare/v1.8.0...v1.8.1) (2026-11-22)

### Bug Fixes

* **app:** class a rejected swarm run as receipt_invalid ([#379](https://github.com/baphled/FlowState/issues/379)) ([d506e85](https://github.com/baphled/FlowState/commit/d506e85865227a5f958931d30ec54f5407ebd61b))
* **app:** let a cancelled caller stop a swarm run ([#373](https://github.com/baphled/FlowState/issues/373)) ([7d8c959](https://github.com/baphled/FlowState/commit/7d8c959c684100f2da0560da60616327909ce74b))
* **engine:** stop a cancelled gate's whole process group ([#380](https://github.com/baphled/FlowState/issues/380)) ([e24aa1e](https://github.com/baphled/FlowState/commit/e24aa1e515204266551ee34f48cbdd5a2628e598))
* **provider:** keep a length finish reason once the stream reports it ([#383](https://github.com/baphled/FlowState/issues/383)) ([d81d1ed](https://github.com/baphled/FlowState/commit/d81d1ed616aaff22190174dd3dcaedc880d7ee09))
* **provider:** send an explicit z.ai token limit as given ([#375](https://github.com/baphled/FlowState/issues/375)) ([61e8234](https://github.com/baphled/FlowState/commit/61e82345e0a54456524f70136897c1ace3f92eda))
* **session:** cancel a run when the terminal hangs up ([#382](https://github.com/baphled/FlowState/issues/382)) ([87f5a50](https://github.com/baphled/FlowState/commit/87f5a505c61282627ac11d14f6b0d6469d0fdc27))
* **store:** order sessions, messages and swarm runs chronologically ([#381](https://github.com/baphled/FlowState/issues/381)) ([4c1185f](https://github.com/baphled/FlowState/commit/4c1185f22b88e8091fc3df74e1502a783ed4458a))
* **workflow:** let admission accept attested file deletions ([#374](https://github.com/baphled/FlowState/issues/374)) ([1bba090](https://github.com/baphled/FlowState/commit/1bba090805e3aafa06d79fbc57888eac63b3e42e))

### Code Refactoring

* **engine:** remove the unused legacy runtime package ([#377](https://github.com/baphled/FlowState/issues/377)) ([82f774d](https://github.com/baphled/FlowState/commit/82f774dfff2eb032a0a34d462b93a8a273af6ee9))

## [1.8.0](https://github.com/baphled/FlowState/compare/v1.7.1...v1.8.0) (2026-11-21)

### Features

* **session:** report a truncated final turn in session doctor ([#362](https://github.com/baphled/FlowState/issues/362)) ([6fcf6b6](https://github.com/baphled/FlowState/commit/6fcf6b6241c5e51460e16218183f877d6819d93c))

### Bug Fixes

* **build:** harden the local preflight and pin ci against drift ([#371](https://github.com/baphled/FlowState/issues/371)) ([ad0ce86](https://github.com/baphled/FlowState/commit/ad0ce86fdde7fdd51f8e1a5683a14729e2445ce7))
* **provider:** keep the anthropic subscription child on the subscription ([#365](https://github.com/baphled/FlowState/issues/365)) ([acd422d](https://github.com/baphled/FlowState/commit/acd422d30a89ba405d0ec7273786e9a4c440e713))
* **provider:** report the finish reason on every z.ai route ([#370](https://github.com/baphled/FlowState/issues/370)) ([027d628](https://github.com/baphled/FlowState/commit/027d628ecd5a236d707115c03870cc85a20409c4))
* **server:** answer cancelled reads correctly and refuse an exposed bind ([#367](https://github.com/baphled/FlowState/issues/367)) ([e0b9424](https://github.com/baphled/FlowState/commit/e0b9424b432c33665628698b33cb5a8e7873decb))
* **server:** decode the create body once and make stream specs fail fast ([#368](https://github.com/baphled/FlowState/issues/368)) ([8ff70ba](https://github.com/baphled/FlowState/commit/8ff70ba459bec256111765b499c7ec4a26fd2825))
* **session:** report only provider failures as provider errors ([#361](https://github.com/baphled/FlowState/issues/361)) ([3e6c55b](https://github.com/baphled/FlowState/commit/3e6c55bfda2e34b11141b9872457ecdb2fe7df4e))
* **session:** surface truncation and classify internal failures clearly ([#366](https://github.com/baphled/FlowState/issues/366)) ([a707c0e](https://github.com/baphled/FlowState/commit/a707c0ecc3dacaa0a026a6f8ea697c0afcf1ee23))
* **workflow:** publish a waiting admission as pending, not failure ([#369](https://github.com/baphled/FlowState/issues/369)) ([54ebd6d](https://github.com/baphled/FlowState/commit/54ebd6d9e99138f46af33cefce51c95e5a186884))
* **workflow:** stop re-publishing admission statuses for unadmitted heads ([#364](https://github.com/baphled/FlowState/issues/364)) ([032e772](https://github.com/baphled/FlowState/commit/032e772198b7969aefb011861475b7147948ef97))

## [1.7.1](https://github.com/baphled/FlowState/compare/v1.7.0...v1.7.1) (2026-11-21)

### Bug Fixes

* **app:** fail a turn on persistence errors and record its finish reason ([#358](https://github.com/baphled/FlowState/issues/358)) ([41903a0](https://github.com/baphled/FlowState/commit/41903a08b5fc1a40d5577c5c1a35ba9b58a7784e))
* **provider:** report neutral finish reasons on the anthropic subscription route ([#357](https://github.com/baphled/FlowState/issues/357)) ([36f80bb](https://github.com/baphled/FlowState/commit/36f80bbaddb039ba6f14b33fa7b843f1186fabde))

## [1.7.0](https://github.com/baphled/FlowState/compare/v1.6.1...v1.7.0) (2026-11-21)

### Features

* **config:** give the cli its own providers.yaml ([#356](https://github.com/baphled/FlowState/issues/356)) ([6ec9f49](https://github.com/baphled/FlowState/commit/6ec9f49804c8ba56a9301aec0a65942a2e0b60de))

## [1.6.1](https://github.com/baphled/FlowState/compare/v1.6.0...v1.6.1) (2026-11-21)

### Bug Fixes

* **provider:** send an empty system prompt on the anthropic subscription route ([#355](https://github.com/baphled/FlowState/issues/355)) ([30941c8](https://github.com/baphled/FlowState/commit/30941c8075673a185e605f1f553dab8e1ad54cd8))

## [1.6.0](https://github.com/baphled/FlowState/compare/v1.5.0...v1.6.0) (2026-11-21)

### Features

* **build:** add a local preflight mirroring the blocking ci jobs ([#348](https://github.com/baphled/FlowState/issues/348)) ([511932d](https://github.com/baphled/FlowState/commit/511932d44fcc01b6eddd3ea0fcd2d6050ebcb099))
* **provider:** add anthropic subscription provider ([#345](https://github.com/baphled/FlowState/issues/345)) ([c1d6f49](https://github.com/baphled/FlowState/commit/c1d6f49edc9d3797432e04d8ec9cb94189a4e6b5))
* **provider:** add api key authentication to the anthropic provider ([#354](https://github.com/baphled/FlowState/issues/354)) ([8cd2207](https://github.com/baphled/FlowState/commit/8cd2207810b00cb4fd93a5644e518c9969938c8f))
* **provider:** run anthropic through the claude code binary ([#347](https://github.com/baphled/FlowState/issues/347)) ([6627bcb](https://github.com/baphled/FlowState/commit/6627bcb7938c439655630be99b1c3f934d318a09))
* **server:** add budget and steering endpoints ([#338](https://github.com/baphled/FlowState/issues/338)) ([4fbcbd9](https://github.com/baphled/FlowState/commit/4fbcbd941aa0a5eb3603e4af5aff05d30ef155f5))
* **server:** add events stream run and session creation endpoints ([#340](https://github.com/baphled/FlowState/issues/340)) ([131b1d3](https://github.com/baphled/FlowState/commit/131b1d33e4d3588353f8647030f7ee979f4db9fd))
* **server:** add swarm and receipt endpoints ([#339](https://github.com/baphled/FlowState/issues/339)) ([4d86c3c](https://github.com/baphled/FlowState/commit/4d86c3c459975d129c9bcdb71b0cecb97ab24ed9))

### Bug Fixes

* **app:** append session.cancelled before the cancelled status ([#342](https://github.com/baphled/FlowState/issues/342)) ([226149e](https://github.com/baphled/FlowState/commit/226149ed13c58706cadbb476ddc12d6160a5af6c))
* **app:** record the provider error before marking a loop run failed ([#352](https://github.com/baphled/FlowState/issues/352)) ([8446e43](https://github.com/baphled/FlowState/commit/8446e4321deab31f99be0a63617500d4694fac00))
* **ci:** size pr labels against the kind-aware review budget ([#341](https://github.com/baphled/FlowState/issues/341)) ([c337adc](https://github.com/baphled/FlowState/commit/c337adce0a1e9087781bd2ccc78732c69b8d3252))
* **provider:** close review findings on the anthropic provider ([#350](https://github.com/baphled/FlowState/issues/350)) ([c0e4ec7](https://github.com/baphled/FlowState/commit/c0e4ec7b609a60a534a5e8c7406cd000d40eb728))
* **server:** bound and strictly decode request bodies ([#351](https://github.com/baphled/FlowState/issues/351)) ([8d4e57f](https://github.com/baphled/FlowState/commit/8d4e57f76c1ab39dc72a2ff1514ef64f04b2e4fc))
* **server:** cancel reads and finish writes on shutdown ([#343](https://github.com/baphled/FlowState/issues/343)) ([dca3721](https://github.com/baphled/FlowState/commit/dca37216635b09485250aa13a1e353342ad60322))
* **server:** validate the events cursor and pin stream behaviour ([#353](https://github.com/baphled/FlowState/issues/353)) ([46e7313](https://github.com/baphled/FlowState/commit/46e7313766aad4ca77cd2a3c4522553aa15c2928))
* **workflow:** keep the admission publisher alive through skew and restarts ([#346](https://github.com/baphled/FlowState/issues/346)) ([7795ae0](https://github.com/baphled/FlowState/commit/7795ae06db97144737b2a737a2eb387d099fe74e))
* **workflow:** make the merge admission job a publisher liveness monitor ([#349](https://github.com/baphled/FlowState/issues/349)) ([98f859b](https://github.com/baphled/FlowState/commit/98f859b38eb80fa7fabbf5328576a90c425859ae))

## [1.5.0](https://github.com/baphled/FlowState/compare/v1.4.0...v1.5.0) (2026-11-20)

### Features

* **build:** add a kind-aware changed-path budget ([#335](https://github.com/baphled/FlowState/issues/335)) ([3d5438a](https://github.com/baphled/FlowState/commit/3d5438a791c116630bcc25d9a9f22bd51ee822ac))
* **build:** confine net/http to transport adapters via internal/server ([#331](https://github.com/baphled/FlowState/issues/331)) ([fc73cf1](https://github.com/baphled/FlowState/commit/fc73cf10de80753a22e94ed4eaaa6c8fdd6a48fb))
* **server:** add serve skeleton with health and session list/get ([#336](https://github.com/baphled/FlowState/issues/336)) ([22a7942](https://github.com/baphled/FlowState/commit/22a7942c6d56bd27c1accd061169191124653f68))
* **server:** add session close cancel and doctor endpoints ([#337](https://github.com/baphled/FlowState/issues/337)) ([218b549](https://github.com/baphled/FlowState/commit/218b549b3d1134ae009692175c9fa4a0679ffa06))
* **session:** add read-only session doctor diagnosis ([#330](https://github.com/baphled/FlowState/issues/330)) ([aab65b9](https://github.com/baphled/FlowState/commit/aab65b9dd9b3e6086cd86822b32bb24ddc6a8245))

### Bug Fixes

* **app:** count content deltas as crash run-activity evidence ([#332](https://github.com/baphled/FlowState/issues/332)) ([038fda7](https://github.com/baphled/FlowState/commit/038fda73f51ae227f1241179bf0ee5d832fa5dbe))
* **build:** allow cmd to import the server adapter in contract lint ([#334](https://github.com/baphled/FlowState/issues/334)) ([4308edd](https://github.com/baphled/FlowState/commit/4308eddc4146967cd309b54f5a3f4e3a868dd5eb))

## [1.4.0](https://github.com/baphled/FlowState/compare/v1.3.0...v1.4.0) (2026-11-19)

### Features

* **app:** budget overview wrapper on the owning layer ([#327](https://github.com/baphled/FlowState/issues/327)) ([1496d56](https://github.com/baphled/FlowState/commit/1496d56bcefff642932ace414ec3699e5d58d882))
* **session:** schema keys for message tool and swarm outputs ([#326](https://github.com/baphled/FlowState/issues/326)) ([faf1560](https://github.com/baphled/FlowState/commit/faf1560dde492fa50b418c95437b516b54256b27))

### Bug Fixes

* **workflow:** distinguish budget gate failure classes on push ([#328](https://github.com/baphled/FlowState/issues/328)) ([4661767](https://github.com/baphled/FlowState/commit/466176714e861eb383def5402efd312648306a5b))
* **workflow:** skip pr budget gate on release aggregate pushes ([#325](https://github.com/baphled/FlowState/issues/325)) ([b97401f](https://github.com/baphled/FlowState/commit/b97401f3e8ee85496d9a0b6bfe70a8915ed45cbe))

## [1.3.0](https://github.com/baphled/FlowState/compare/v1.2.1...v1.3.0) (2026-11-19)

### Features

* **app:** child runs draw from budget reservations ([#313](https://github.com/baphled/FlowState/issues/313)) ([65cb11b](https://github.com/baphled/FlowState/commit/65cb11bb0e994c18aca611688563eabffe2c2076))
* **app:** child-session creation wrapper ([#310](https://github.com/baphled/FlowState/issues/310)) ([11fd887](https://github.com/baphled/FlowState/commit/11fd8870a8889687798a4e33a623a83b197cc972))
* **app:** delegation chain queries with depth enforcement ([#317](https://github.com/baphled/FlowState/issues/317)) ([f4539af](https://github.com/baphled/FlowState/commit/f4539afb9d42edf864f44959c4d0b4e447362d4a))
* **app:** durable steering message ledger with run-preamble drain ([#318](https://github.com/baphled/FlowState/issues/318)) ([baf1cae](https://github.com/baphled/FlowState/commit/baf1cae7e204d60e04cc44ea458d2809eac796f2))
* **app:** swarm execution wiring for delegated children ([#322](https://github.com/baphled/FlowState/issues/322)) ([a609f4e](https://github.com/baphled/FlowState/commit/a609f4e425baf8ba298eb53b20a74271fe9e9375))
* **app:** swarm validate and run commands ([#323](https://github.com/baphled/FlowState/issues/323)) ([86d7d53](https://github.com/baphled/FlowState/commit/86d7d5379513d41021fea18300fd6824bbca8e4a))
* **session:** budget reservations and overview on the session surface ([#315](https://github.com/baphled/FlowState/issues/315)) ([3d0bc0b](https://github.com/baphled/FlowState/commit/3d0bc0ba03db8842e94907983438dfce48ba06f3))
* **session:** child sessions via session new --parent ([#311](https://github.com/baphled/FlowState/issues/311)) ([ccb8372](https://github.com/baphled/FlowState/commit/ccb83724b6a16d6250fbc7825a6dbc950052f790))
* **session:** events --follow tails child streams ([#321](https://github.com/baphled/FlowState/issues/321)) ([4b2eebf](https://github.com/baphled/FlowState/commit/4b2eebffa15f3fe5aec3b3dfb6aa61a039243840))
* **session:** steering directives via session message ([#319](https://github.com/baphled/FlowState/issues/319)) ([1edcffd](https://github.com/baphled/FlowState/commit/1edcffdba9f8d89628c60d8f564ee17303f61bd1))
* **store:** durable budget reservations ledger ([#312](https://github.com/baphled/FlowState/issues/312)) ([dba96b9](https://github.com/baphled/FlowState/commit/dba96b912e78a925c4378817ea8daefe790631e7))
* **store:** durable swarm-run record ([#320](https://github.com/baphled/FlowState/issues/320)) ([036836b](https://github.com/baphled/FlowState/commit/036836b853ff05fb405c06973ad9cffeae664599))
* **store:** gorm-managed schema for the session store ([#308](https://github.com/baphled/FlowState/issues/308)) ([7f7fee5](https://github.com/baphled/FlowState/commit/7f7fee5f57c43cc4a3a00f08d00e16a7dc4f879a))
* **store:** orm session writer with child-session linkage ([#309](https://github.com/baphled/FlowState/issues/309)) ([c6670f6](https://github.com/baphled/FlowState/commit/c6670f64296a096d062098f28b84ea1fb49ac308))

### Bug Fixes

* **app:** resolve run budgets on every run path ([#314](https://github.com/baphled/FlowState/issues/314)) ([eb0da94](https://github.com/baphled/FlowState/commit/eb0da94fbd898d973855b1a246139d04732c2561))
* **ci:** close unbalanced fi in ci.yml budget fallback branch ([#307](https://github.com/baphled/FlowState/issues/307)) ([9f4a044](https://github.com/baphled/FlowState/commit/9f4a044092690916b57355ae87d0ec6493281a6b))

## [1.2.1](https://github.com/baphled/FlowState/compare/v1.2.0...v1.2.1) (2026-11-18)

### Bug Fixes

* **app:** accept m1-dogfood in receipt capability enum ([#306](https://github.com/baphled/FlowState/issues/306)) ([c41e25b](https://github.com/baphled/FlowState/commit/c41e25ba9b2d0521269e0cacef318b8ca2468d20))
* **ci:** pre-commit budget hook derives kind from branch prefix ([#305](https://github.com/baphled/FlowState/issues/305)) ([0146b61](https://github.com/baphled/FlowState/commit/0146b61cc3768656300a6469bc76eb06894a8b60))

## [1.2.0](https://github.com/baphled/FlowState/compare/v1.1.0...v1.2.0) (2026-11-18)

### Features

* **app:** crash-recovery detection and recovery for session run ([#296](https://github.com/baphled/FlowState/issues/296)) ([d9d5dee](https://github.com/baphled/FlowState/commit/d9d5dee35c3fcff410d427b853d0f08b0282a898))
* **app:** schema-validate --json output against schemas ([#295](https://github.com/baphled/FlowState/issues/295)) ([0822225](https://github.com/baphled/FlowState/commit/08222256e3a4b47d7edfa8504c3d916aacee9e77))

## [1.1.0](https://github.com/baphled/FlowState/compare/v1.0.0...v1.1.0) (2026-11-18)

### Features

* **app:** add cancellation cascade over child links ([#166](https://github.com/baphled/FlowState/issues/166)) ([8a8aad4](https://github.com/baphled/FlowState/commit/8a8aad4bd90dcbf89b33412873ec7761041d516b))
* **app:** add child-session linkage to admission control ([#163](https://github.com/baphled/FlowState/issues/163)) ([55c89ae](https://github.com/baphled/FlowState/commit/55c89ae9ec4b7c54fbacbe0fa5ed5e74575e7175))
* **app:** add configured swarm manifest with completion gates ([#168](https://github.com/baphled/FlowState/issues/168)) ([ccb248b](https://github.com/baphled/FlowState/commit/ccb248b7417cc11b438e968211804b081babd738))
* **app:** add dogfood run with double live gate and receipt ([#149](https://github.com/baphled/FlowState/issues/149)) ([4639f3a](https://github.com/baphled/FlowState/commit/4639f3ab2c2515d86c60f7425c5c7f7e4f860aa3))
* **app:** add fail-closed recovery decision from checkpoints ([#167](https://github.com/baphled/FlowState/issues/167)) ([b2d0a3c](https://github.com/baphled/FlowState/commit/b2d0a3cedd3cc24e06e5c5cb68e4208867ab2bf8))
* **app:** add hierarchical budget pool for swarm child turns ([#162](https://github.com/baphled/FlowState/issues/162)) ([3f3f95e](https://github.com/baphled/FlowState/commit/3f3f95e0ce947565ab9ee732f9e25f013b3500b0))
* **app:** add reservation ledger for hierarchical budget accounting ([#164](https://github.com/baphled/FlowState/issues/164)) ([7ed2b30](https://github.com/baphled/FlowState/commit/7ed2b30a921759fed825e305964c7cedc59f8000))
* **app:** add steering queue for mid-run child direction ([#165](https://github.com/baphled/FlowState/issues/165)) ([a4373a1](https://github.com/baphled/FlowState/commit/a4373a149206d883abe2bfd84550608008c7a720))
* **app:** add swarm admission control with scope-bound graph validation ([#160](https://github.com/baphled/FlowState/issues/160)) ([9d8a67f](https://github.com/baphled/FlowState/commit/9d8a67fb9cf4a016125daa92630de185dcb792c4))
* **app:** add the closed cli error-code set ([#138](https://github.com/baphled/FlowState/issues/138)) ([67b1ae2](https://github.com/baphled/FlowState/commit/67b1ae2b6e15fb945566f7dc48172c63260d85c5)), closes [#126](https://github.com/baphled/FlowState/issues/126)
* **app:** additive turn engine with budget support ([#115](https://github.com/baphled/FlowState/issues/115)) ([9ec5732](https://github.com/baphled/FlowState/commit/9ec5732a8d7c41a5168a254ea839daa2d2001b83)), closes [#103](https://github.com/baphled/FlowState/issues/103)
* **app:** deterministic session composition from flowstate.json ([#292](https://github.com/baphled/FlowState/issues/292)) ([ccd7a6f](https://github.com/baphled/FlowState/commit/ccd7a6f716a92a43487c961f8b211342c3a7cc6c))
* **app:** emit receipts in the v2 acceptance schema ([#159](https://github.com/baphled/FlowState/issues/159)) ([257f6d2](https://github.com/baphled/FlowState/commit/257f6d20d83cdc879ee5739f093911ee2d0cf12f)), closes [#144](https://github.com/baphled/FlowState/issues/144)
* **app:** expose registered session tool definitions ([#219](https://github.com/baphled/FlowState/issues/219)) ([8458f4d](https://github.com/baphled/FlowState/commit/8458f4d1f6dd92e067f9810d6b7b3d81aba24a8c))
* **app:** load swarm manifests and drive admission through gates ([#180](https://github.com/baphled/FlowState/issues/180)) ([a1a9074](https://github.com/baphled/FlowState/commit/a1a9074d3e6d54f8880a72320bebf258f25fd127))
* **app:** m2 provider-driven execution loop ([#260](https://github.com/baphled/FlowState/issues/260)) ([b644958](https://github.com/baphled/FlowState/commit/b644958eb2de68aa9b349683c864df1390a46e04))
* **app:** per-call correlated event sink adapter ([#259](https://github.com/baphled/FlowState/issues/259)) ([04c72b8](https://github.com/baphled/FlowState/commit/04c72b8fa731dce18e37ebf3f4d610684af2752f))
* **app:** rename dogfood seams to selftest domain terms ([#150](https://github.com/baphled/FlowState/issues/150)) ([e4cc427](https://github.com/baphled/FlowState/commit/e4cc4274a9ea9820cd10c307277c01175fd0c9bd))
* **app:** replay bounded correlated conversation history ([#220](https://github.com/baphled/FlowState/issues/220)) ([b090d44](https://github.com/baphled/FlowState/commit/b090d449bac209e9797293687491faa305556cdb))
* **app:** resume paused sessions explicitly on session run ([#282](https://github.com/baphled/FlowState/issues/282)) ([347411d](https://github.com/baphled/FlowState/commit/347411d0b89a0a045623163219f54a6dbee9e2ff))
* **app:** wire --budget and --max-tokens through session run ([#141](https://github.com/baphled/FlowState/issues/141)) ([52d3e89](https://github.com/baphled/FlowState/commit/52d3e890ae5342108d7cad49bb2f307401a869d1))
* **app:** wire the tool execution loop into session run ([#278](https://github.com/baphled/FlowState/issues/278)) ([16f97c9](https://github.com/baphled/FlowState/commit/16f97c959d66dc0f206a3971a1f1f89126b6a7aa))
* **build:** live working-tree pr size feedback with commit-time hooks ([#113](https://github.com/baphled/FlowState/issues/113)) ([a85b18d](https://github.com/baphled/FlowState/commit/a85b18d41596f856a967721e0014cd21bbfca125))
* **ci:** enforce typed review budgets in pre-push qualification ([#272](https://github.com/baphled/FlowState/issues/272)) ([2218bc8](https://github.com/baphled/FlowState/commit/2218bc892eee70ec8eb1b845b71949e88b2e0d63))
* **ci:** wire review-handoff scripts into ci-next workflow ([#267](https://github.com/baphled/FlowState/issues/267)) ([2b37fb2](https://github.com/baphled/FlowState/commit/2b37fb222c6ebee8237893eaa13713e04763c0d8))
* **config:** honour providers.zai.plan and host from config.yaml ([#174](https://github.com/baphled/FlowState/issues/174)) ([3d41d73](https://github.com/baphled/FlowState/commit/3d41d73e976d15cbbae08715122aaacffe8fd5bd))
* **engine:** explicit m1 composition root ([#41](https://github.com/baphled/FlowState/issues/41)) ([9c3d775](https://github.com/baphled/FlowState/commit/9c3d77567016f1546c604d75a7c6a4279f5143be))
* **engine:** t019 sqlite driver qualification (rework of [#27](https://github.com/baphled/FlowState/issues/27)) ([#48](https://github.com/baphled/FlowState/issues/48)) ([a85052e](https://github.com/baphled/FlowState/commit/a85052e773ddec76dca25c647b54afc91826ab04))
* **provider:** add structured tool call contracts ([#217](https://github.com/baphled/FlowState/issues/217)) ([fb23bcc](https://github.com/baphled/FlowState/commit/fb23bcc3699f1adaf5a77771b4ade62ca21a6b6e))
* **provider:** add z.ai adapter and provider registry (m1-provider) ([#49](https://github.com/baphled/FlowState/issues/49)) ([d975ede](https://github.com/baphled/FlowState/commit/d975ede19a21cbf7d1c4ec28b9029f29bd935d6d))
* **provider:** decode zai coding tool streams ([#218](https://github.com/baphled/FlowState/issues/218)) ([a6e8055](https://github.com/baphled/FlowState/commit/a6e8055bac1a740dda690c7ff8905c336eb22d01))
* **provider:** default coding route to openai coding endpoint ([#176](https://github.com/baphled/FlowState/issues/176)) ([fd60b72](https://github.com/baphled/FlowState/commit/fd60b726d416d4fcc4e74a0176bdfbe26478eb64))
* **provider:** pass max_tokens through to the z.ai request body ([#142](https://github.com/baphled/FlowState/issues/142)) ([c9346fc](https://github.com/baphled/FlowState/commit/c9346fc569b256141669b5b474431d7248520d69))
* **provider:** route zai coding plan via anthropic-compatible endpoint ([#171](https://github.com/baphled/FlowState/issues/171)) ([c426fb3](https://github.com/baphled/FlowState/commit/c426fb3d4807054c77d71d67a9dabb780da9e2e8))
* **runtime:** skill loader and event-conditioned hook runner ([#183](https://github.com/baphled/FlowState/issues/183)) ([9e66c05](https://github.com/baphled/FlowState/commit/9e66c0548009d1b7bf12d81b62d95f15d6414982))
* **session:** add --model override to session run ([#157](https://github.com/baphled/FlowState/issues/157)) ([16e9f8f](https://github.com/baphled/FlowState/commit/16e9f8f24681287c6572da42c4778c42a2203cf7))
* **session:** add fresh-harness session/turn primitives with ordered events ([1d039e5](https://github.com/baphled/FlowState/commit/1d039e538856991b8abe06780556a0bd973ba5fd))
* **session:** add live self-test task mode to session run ([#154](https://github.com/baphled/FlowState/issues/154)) ([b04c351](https://github.com/baphled/FlowState/commit/b04c3516a790cd692e0bd7ef890a611841699cca))
* **session:** add session cancel and sigint exit 130 ([#143](https://github.com/baphled/FlowState/issues/143)) ([a5b08e3](https://github.com/baphled/FlowState/commit/a5b08e363268b68c72391ee6bcd9b13f38475515))
* **session:** add session/turn primitives with ordered events ([e0cbe39](https://github.com/baphled/FlowState/commit/e0cbe397f2bf60462c5ad3a55cf5eabf0ece9c15)), closes [#19](https://github.com/baphled/FlowState/issues/19)
* **session:** consumer-side session repo and event log ports ([#45](https://github.com/baphled/FlowState/issues/45)) ([f36345d](https://github.com/baphled/FlowState/commit/f36345d48e4c24946cca50a8a23c2d588ef89e0a))
* **session:** engine turn loop runs real provider turn with ordered events ([#50](https://github.com/baphled/FlowState/issues/50)) ([6539607](https://github.com/baphled/FlowState/commit/65396071d9c958bafe53f2e66e32593923069b11))
* **storage:** add receipts-table insert accessor ([#145](https://github.com/baphled/FlowState/issues/145)) ([6bbbb6c](https://github.com/baphled/FlowState/commit/6bbbb6c101fc19120fd5b02e406b88530212c9b8))
* **storage:** index receipt_ref on verified receipt insertion ([#148](https://github.com/baphled/FlowState/issues/148)) ([8547cf4](https://github.com/baphled/FlowState/commit/8547cf4925d851fe18ebd3a229453ce99befb33a))
* **store:** add durable agent item leases with fencing tokens ([#161](https://github.com/baphled/FlowState/issues/161)) ([8d6637b](https://github.com/baphled/FlowState/commit/8d6637b599f8f70c699a6c61105f452e75ccb317))
* **store:** add replay transcript and receipt validate commands ([#144](https://github.com/baphled/FlowState/issues/144)) ([1cc6d53](https://github.com/baphled/FlowState/commit/1cc6d53bec16942288260de5dd0aef1fe3eafb97)), closes [#nosec](https://github.com/baphled/FlowState/issues/nosec)
* **store:** add transactional event writer pause and resume ([#76](https://github.com/baphled/FlowState/issues/76)) ([dcc5d85](https://github.com/baphled/FlowState/commit/dcc5d85f6e86c4c570f1028206715bbc9bcc364a))
* **store:** emit member receipts for any admitted swarm packet ([#182](https://github.com/baphled/FlowState/issues/182)) ([741b060](https://github.com/baphled/FlowState/commit/741b0600312530c429be7e9705938b9d3e131b4a))
* **tests:** add end-to-end cli contract matrix suite ([677f0b7](https://github.com/baphled/FlowState/commit/677f0b717be99062a715d9b4a33d6318a12f0e12))
* **tests:** add m1 receipt schema validation ([#72](https://github.com/baphled/FlowState/issues/72)) ([981f276](https://github.com/baphled/FlowState/commit/981f276a4b8753905d521ae324173b02dac6e622)), closes [#71](https://github.com/baphled/FlowState/issues/71)
* **tests:** va-d checks, exit matrix and projection support ([#111](https://github.com/baphled/FlowState/issues/111)) ([e3bc588](https://github.com/baphled/FlowState/commit/e3bc58811bf5fce157c06275b2c822d4bddab706)), closes [#73](https://github.com/baphled/FlowState/issues/73)
* **tools:** add exec.run session tool ([#214](https://github.com/baphled/FlowState/issues/214)) ([c4daef4](https://github.com/baphled/FlowState/commit/c4daef4b6110ebee3436ae5d2b5232912473ef1e))
* **tools:** add fs read/write tools with workdir confinement ([#209](https://github.com/baphled/FlowState/issues/209)) ([98d3269](https://github.com/baphled/FlowState/commit/98d32691d450bc992b810197a8161f4518e24faa))
* **tools:** add fs.edit session tool ([#213](https://github.com/baphled/FlowState/issues/213)) ([e60052f](https://github.com/baphled/FlowState/commit/e60052f8381c172dc5067bae688270c6dafaf5c1))
* **tools:** wire fs tools into session cli via app layer ([#210](https://github.com/baphled/FlowState/issues/210)) ([8ce87cc](https://github.com/baphled/FlowState/commit/8ce87cc4d1351af1f4f7340cb61358020e6f04c8))
* **workflow:** add exact-head review handoff ([#265](https://github.com/baphled/FlowState/issues/265)) ([dd04ea2](https://github.com/baphled/FlowState/commit/dd04ea252b4e5bcfbe0bbb568d00e9218d1d02af))
* **workflow:** validate local dropbox config and route reads via localdropbox ([#277](https://github.com/baphled/FlowState/issues/277)) ([b5d0467](https://github.com/baphled/FlowState/commit/b5d046743a1b5ec84c00f7f4952e003446bd0141))

### Bug Fixes

* **app:** classify unknown tool surface as usage, not provider error ([2b79b25](https://github.com/baphled/FlowState/commit/2b79b25db364c33b0c70f1020db70b3874e4ccd7))
* **app:** session commands wire app, not session or store ([#290](https://github.com/baphled/FlowState/issues/290)) ([0aeb26a](https://github.com/baphled/FlowState/commit/0aeb26aa0fc498410af83b6cd381c48c07e4b025))
* **ci:** authenticate reviewer signatures and execution bindings ([#238](https://github.com/baphled/FlowState/issues/238)) ([9a800da](https://github.com/baphled/FlowState/commit/9a800daf4d00c37578db3c2c439ad09ec1b05ccb))
* **ci:** carry the pr number in the squash merge subject ([#289](https://github.com/baphled/FlowState/issues/289)) ([1fd7d4b](https://github.com/baphled/FlowState/commit/1fd7d4b8322308be8db1aeb90f6d3208807570c1))
* **ci:** enforce required pr policy checks in build ([#193](https://github.com/baphled/FlowState/issues/193)) ([1993e82](https://github.com/baphled/FlowState/commit/1993e829a1dce185bc9970af9e5ce0f9fc627f20))
* **ci:** enforce trusted python source quality ([#236](https://github.com/baphled/FlowState/issues/236)) ([b01168f](https://github.com/baphled/FlowState/commit/b01168ff2ec16ef47382b485190186e946fd9978))
* **ci:** execute owning tests from committed tree snapshot ([#257](https://github.com/baphled/FlowState/issues/257)) ([4dd4744](https://github.com/baphled/FlowState/commit/4dd474452ac0b93f9c63f4555bdc3a19decbbe36))
* **ci:** issue scoped ephemeral app status credentials ([#239](https://github.com/baphled/FlowState/issues/239)) ([941fd02](https://github.com/baphled/FlowState/commit/941fd02f608cdee67ccf4b4cb7140ffbec487dd3))
* **ci:** prevent untrusted PR text in workflows ([#192](https://github.com/baphled/FlowState/issues/192)) ([374cb3d](https://github.com/baphled/FlowState/commit/374cb3df19893c0063d839eaf3fa8fc1b067ce71))
* **ci:** reject skipped owner tests in python contract ([#258](https://github.com/baphled/FlowState/issues/258)) ([589693f](https://github.com/baphled/FlowState/commit/589693fd1f99ba9e35f6b6ed7f9a5b83f4535f78))
* **ci:** reject squash tips without project metadata trailer ([f8ccf42](https://github.com/baphled/FlowState/commit/f8ccf4269508897705f5aa8cd659fda5794a194b))
* **ci:** reject validation-time admission state drift ([#237](https://github.com/baphled/FlowState/issues/237)) ([97e32fb](https://github.com/baphled/FlowState/commit/97e32fbd26f6eee0d1517da2fbe079fa2c4019e3))
* **ci:** repair squash merge body line length ([ed1df96](https://github.com/baphled/FlowState/commit/ed1df96178f5213f71d654ae89a0583a89871faa))
* **ci:** require authenticated review on admission success ([#240](https://github.com/baphled/FlowState/issues/240)) ([c27a0eb](https://github.com/baphled/FlowState/commit/c27a0ebc14e580d375c39f2c278edae61fd82f15))
* **ci:** restore single project-metadata trailer on tip ([4bf4ddf](https://github.com/baphled/FlowState/commit/4bf4ddf7c78808c3c495913fe2f046616e2c71e4))
* **ci:** specific error for merge commits with multiple project-metadata trailers ([#206](https://github.com/baphled/FlowState/issues/206)) ([7ab5521](https://github.com/baphled/FlowState/commit/7ab5521fd8d8ec56f977b8d0c6c5d2a4ef02ee35))
* **ci:** structural squash trailer merge admission policy ([47005a9](https://github.com/baphled/FlowState/commit/47005a9dfe36b6095aa57ea2292249e5cdda6a93))
* **ci:** supply project-metadata trailer on squash merges ([f7195dd](https://github.com/baphled/FlowState/commit/f7195dd1e9122f246812a51b7dff4b29505e160a))
* **ci:** use first parent base for push events in next ci workflow ([#197](https://github.com/baphled/FlowState/issues/197)) ([988a5a0](https://github.com/baphled/FlowState/commit/988a5a0baa8581e7c710e703c6744412894da66c))
* **ci:** validate live pull request titles on reruns ([#280](https://github.com/baphled/FlowState/issues/280)) ([00df6a1](https://github.com/baphled/FlowState/commit/00df6a151dfccbbe85c321ce1b677ee8881e1b3a))
* **ci:** verify required checks on exact head before admission success ([#244](https://github.com/baphled/FlowState/issues/244)) ([3541796](https://github.com/baphled/FlowState/commit/3541796c10ca8ad7125394d9ec830b6ca03b1788))
* **deps:** update go toolchain to 1.26.10 ([#203](https://github.com/baphled/FlowState/issues/203)) ([19a1cf0](https://github.com/baphled/FlowState/commit/19a1cf0cbd30f1be0efd2169188d58ec95f81686))
* **lint:** enforce orm-only persistence in changed code ([#184](https://github.com/baphled/FlowState/issues/184)) ([872f95f](https://github.com/baphled/FlowState/commit/872f95f3e58ee576854aa69232cff37bb4a20720))
* **provider:** default z.ai model target to glm-5.3 ([#169](https://github.com/baphled/FlowState/issues/169)) ([bde9573](https://github.com/baphled/FlowState/commit/bde9573302f755be21c56ceea604ad17cc152c57))
* **provider:** default zai plan to coding route ([#204](https://github.com/baphled/FlowState/issues/204)) ([0f738fb](https://github.com/baphled/FlowState/commit/0f738fb4904e6bef40152b87ae628c17f9bf3019))
* **provider:** floor clamped max_tokens at 8192 ([#178](https://github.com/baphled/FlowState/issues/178)) ([4b33ad9](https://github.com/baphled/FlowState/commit/4b33ad9e453dfec8e7831311b2f591da7f5ccd00))
* **provider:** infer anthropic route from config host ([#177](https://github.com/baphled/FlowState/issues/177)) ([ba9146a](https://github.com/baphled/FlowState/commit/ba9146a4412c6a78a143e7978bc76c41e3b0694d)), closes [#176](https://github.com/baphled/FlowState/issues/176)
* **provider:** route coding plan to anthropic base url and clamp max_tokens ([#172](https://github.com/baphled/FlowState/issues/172)) ([0661884](https://github.com/baphled/FlowState/commit/0661884f0eb8ff4a0ac6e2192ddf56989686df9e))
* **provider:** serialise message with lowercase json keys ([#156](https://github.com/baphled/FlowState/issues/156)) ([09cfc79](https://github.com/baphled/FlowState/commit/09cfc7919b80180836f8a0787745d2afa5010893))
* **runtime:** fail closed on rejected swarm packets and missing receipts ([#194](https://github.com/baphled/FlowState/issues/194)) ([5ce6b3d](https://github.com/baphled/FlowState/commit/5ce6b3d8c523df052a46fc7e9e31297e70f57340))
* **runtime:** reject invalid swarm prerequisites before scheduling ([#199](https://github.com/baphled/FlowState/issues/199)) ([fc76d06](https://github.com/baphled/FlowState/commit/fc76d0621dd9a2cafc1b19f7e0748a4fc9b5b3e6))
* **runtime:** reject widened child scope during admission ([#195](https://github.com/baphled/FlowState/issues/195)) ([79ca786](https://github.com/baphled/FlowState/commit/79ca786cb4d7ef59d04dd4382b004c137addf4ee))
* **security:** bump go 1.26.11 and add interim merge-admission producer ([#243](https://github.com/baphled/FlowState/issues/243)) ([e03f2ea](https://github.com/baphled/FlowState/commit/e03f2ea36b41fd10c5d81bcd8b2f0e663bcda7bf)), closes [#241](https://github.com/baphled/FlowState/issues/241) [#241](https://github.com/baphled/FlowState/issues/241) [#225](https://github.com/baphled/FlowState/issues/225) [#225](https://github.com/baphled/FlowState/issues/225)
* **security:** scan next with branch go version ([#196](https://github.com/baphled/FlowState/issues/196)) ([8856bc3](https://github.com/baphled/FlowState/commit/8856bc31dba757bed39877cdd4f0f846309a981a))
* **store:** record truthful session update timestamps ([#63](https://github.com/baphled/FlowState/issues/63)) ([7c57e2d](https://github.com/baphled/FlowState/commit/7c57e2d10b3c0e880a5c0a7c2770214ae9cc19b9))
* **store:** restore paused writers as paused ([#137](https://github.com/baphled/FlowState/issues/137)) ([7cfc097](https://github.com/baphled/FlowState/commit/7cfc09789072e86737158a3baf43ab9ff07867f5))
* **tests:** enforce implementation test-file ownership ([#189](https://github.com/baphled/FlowState/issues/189)) ([a334fcc](https://github.com/baphled/FlowState/commit/a334fcc191356aca7eed72bfa8e7b6fa335587e7))
* **tests:** make the sigint e2e scenario platform-robust ([b21ffd6](https://github.com/baphled/FlowState/commit/b21ffd6a4493c25ac2ed34e6174428c6b1dc6aaf))
* **tests:** reject vacuous and bundled test oracles ([#64](https://github.com/baphled/FlowState/issues/64)) ([1e7be3a](https://github.com/baphled/FlowState/commit/1e7be3a712ee479e60dec5018f7edd17d0033fd4))
* **tools:** advertise the exec allowlist policy at definition and denial ([2b37e33](https://github.com/baphled/FlowState/commit/2b37e339603191daeb91d4af90bffdf291f8206e))
* **workflow:** enforce external metadata and truthful commits ([#62](https://github.com/baphled/FlowState/issues/62)) ([f85ef4a](https://github.com/baphled/FlowState/commit/f85ef4a513aae7b8a3b39c78131125db4cf3844b))
* **workflow:** fail visibly for missing admission result ([#275](https://github.com/baphled/FlowState/issues/275)) ([4dc1c15](https://github.com/baphled/FlowState/commit/4dc1c15c82901818d191b55450f6e42213867d1f))
* **workflow:** package and supervise the admission runner ([#274](https://github.com/baphled/FlowState/issues/274)) ([7e09a34](https://github.com/baphled/FlowState/commit/7e09a346632b6cd248bf8a949127460098db70df))
* **workflow:** pin admission monitor to session startup v2 ([#276](https://github.com/baphled/FlowState/issues/276)) ([be6bc73](https://github.com/baphled/FlowState/commit/be6bc73644da342e83d6b785306f1d39fc4827f3))
* **workflow:** select native flowstate verifier without fallback ([#281](https://github.com/baphled/FlowState/issues/281)) ([962be49](https://github.com/baphled/FlowState/commit/962be49303bcd2c6e77a09dca1ca3cc3aeffc06e))
* **workflow:** validate actual admission evidence before push ([#268](https://github.com/baphled/FlowState/issues/268)) ([8fda247](https://github.com/baphled/FlowState/commit/8fda247f5767a7f605d1ca4596df2103968bd267))

### Code Refactoring

* **app:** absorb the internal-app ports into internal/app ([#125](https://github.com/baphled/FlowState/issues/125)) ([af9208c](https://github.com/baphled/FlowState/commit/af9208cf047a145535639873cfc9167f9857224e))
* **app:** remove internal/validation entirely ([#134](https://github.com/baphled/FlowState/issues/134)) ([2631ddd](https://github.com/baphled/FlowState/commit/2631dddff79683f1aefbbb448ebc5f7c99df8648))
* **app:** retire the validation checks surface ([#133](https://github.com/baphled/FlowState/issues/133)) ([bddb727](https://github.com/baphled/FlowState/commit/bddb7274119a19ec1b45d6086737e8765a9b626c))
* **app:** retire the validation projection and receipt-index specs ([#129](https://github.com/baphled/FlowState/issues/129)) ([1ac1fb2](https://github.com/baphled/FlowState/commit/1ac1fb25db3be697bc5381b0f6b6eedab8822565)), closes [#124](https://github.com/baphled/FlowState/issues/124)
* **app:** retire the validation receipt surface ([#132](https://github.com/baphled/FlowState/issues/132)) ([0e63827](https://github.com/baphled/FlowState/commit/0e63827497c1d0e79a5c20024a60b8731b2a1800)), closes [#124](https://github.com/baphled/FlowState/issues/124)
* **build:** decompose project metadata module into contract-compliant modules ([5715114](https://github.com/baphled/FlowState/commit/5715114e0981d1873d236cb03d3bcaf36f959979))
* **ci:** bound merge admission source ownership ([#227](https://github.com/baphled/FlowState/issues/227)) ([0392a9a](https://github.com/baphled/FlowState/commit/0392a9adab1c509a7b197871fc6f65baf5ab1720))
* **session:** absorb session list/update into store and drop db accessor ([#44](https://github.com/baphled/FlowState/issues/44)) ([12181b0](https://github.com/baphled/FlowState/commit/12181b06008937cb71f435b6390db3159cf90a2b))
* **session:** remove dogfood run command and route ([#153](https://github.com/baphled/FlowState/issues/153)) ([4da2495](https://github.com/baphled/FlowState/commit/4da24950f33dcf1b0f08b857e421424d4795bf6a))
* **storage:** adopt orm for swarm persistence ([#187](https://github.com/baphled/FlowState/issues/187)) ([cf4c6e2](https://github.com/baphled/FlowState/commit/cf4c6e2f5b1a02b89903677b30b530d8e5d1e0e9))
* **tests:** retire the validation exit matrix and check helpers ([#124](https://github.com/baphled/FlowState/issues/124)) ([1570ea9](https://github.com/baphled/FlowState/commit/1570ea9a5bd2dcbb3afa9ce1e0a76f7c8e8fb150))

## 1.0.0 (2026-03-25)

### Features

* **build:** add ai-commit script for proper AI attribution ([5559c18](https://github.com/baphled/FlowState/commit/5559c1836b7ad043f7822fa07cdace9b6155d0f1))
* **build:** add ai-commit skill for attribution workflow ([583dbe3](https://github.com/baphled/FlowState/commit/583dbe32d14de56dba7cf154827a26fa97f4c8ce))
* initial project setup ([6fb6424](https://github.com/baphled/FlowState/commit/6fb642475e5eab5977bfb56e508da1bb1125405a))
* **oauth:** add GitHub OAuth Device Flow with encrypted token storage ([7f457c3](https://github.com/baphled/FlowState/commit/7f457c31049b43b4cd6bcad36f735361ab6cb5ef))
* **provider:** add config and provider infrastructure with OAuth support ([19aab70](https://github.com/baphled/FlowState/commit/19aab70011cd89e801d8950d96aeafc8e4fb184a))

### Bug Fixes

* **ci:** correct gofmt formatting and godog feature paths ([bc6b0eb](https://github.com/baphled/FlowState/commit/bc6b0eb5816bca2af420a29ede98de3667f043d8))
* **ci:** install golangci-lint v2 in release workflow ([8914f88](https://github.com/baphled/FlowState/commit/8914f88eaf8e30706154c1de39cb976b162f7ffe))
* **ci:** pin golangci-lint to v1.59.1 for config v2 support ([1ae7c5d](https://github.com/baphled/FlowState/commit/1ae7c5ddee26ec86a72169ff48acbc78b24c0706))
* **ci:** pin golangci-lint to v2.11.3 (action requires full semver) ([0d61b80](https://github.com/baphled/FlowState/commit/0d61b800f004947122e5b0c5fcb10464fd0286df))
* **ci:** remove golangci-lint, use go vet + staticcheck only ([c55759a](https://github.com/baphled/FlowState/commit/c55759a81141789f74f63ba453010aaba3110420))
* **ci:** update golangci-lint to v1.61.0 ([c71179e](https://github.com/baphled/FlowState/commit/c71179e820e2f2483085831bea6b9bf3f5e8d9e6))
* **ci:** use golangci-lint v1.54.2 (stable, Go 1.25 compatible) ([9a707fc](https://github.com/baphled/FlowState/commit/9a707fce4b8db5b65c5557ba597f7e3d5c6634ea))
* **ci:** use golangci-lint-action@v8 with version v2 ([bd21d93](https://github.com/baphled/FlowState/commit/bd21d93bc025161fdbdc2dc7821cb30a904182dd))
* **lint:** make deadcode fail on actual violations ([536778e](https://github.com/baphled/FlowState/commit/536778e4d9e17c9017b53f0554b93260dba3ff04))
