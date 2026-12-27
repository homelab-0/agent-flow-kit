# Changelog

## [0.48.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.47.0...v0.48.0) (2026-12-27)


### Features

* **pilot:** add the Wayland panel for session controls and approvals ([#552](https://github.com/homelab-0/agent-flow-kit/issues/552)) ([58f73c2](https://github.com/homelab-0/agent-flow-kit/commit/58f73c295f5fdfad71290d2176115ef3fad04d3d))
* **pilot:** answer a page question while a result is opening ([#576](https://github.com/homelab-0/agent-flow-kit/issues/576)) ([14c9c89](https://github.com/homelab-0/agent-flow-kit/commit/14c9c8921a173e8c96ded690c6064142382b3198))
* **pilot:** bind Start and search approval to the current session ([#578](https://github.com/homelab-0/agent-flow-kit/issues/578)) ([ab431a2](https://github.com/homelab-0/agent-flow-kit/commit/ab431a2b5789fc01a4c75d857a25d2b616468ac4))
* **pilot:** check the target again before clicking a search result ([#544](https://github.com/homelab-0/agent-flow-kit/issues/544)) ([2f155d7](https://github.com/homelab-0/agent-flow-kit/commit/2f155d7977250553a8392b9010f23941d2d599db))
* **pilot:** discard stale speech after a microphone gap or sleep ([#542](https://github.com/homelab-0/agent-flow-kit/issues/542)) ([222aefc](https://github.com/homelab-0/agent-flow-kit/commit/222aefc63d1959a6a76bd95961d523245b168afd))
* **pilot:** handle chat and spoken replies in a live session ([#567](https://github.com/homelab-0/agent-flow-kit/issues/567)) ([60bdb8e](https://github.com/homelab-0/agent-flow-kit/commit/60bdb8e1f6649ebd18632a0bcb3fab5d9a8365df))
* **pilot:** launch Chromium in a temporary profile on Linux ([#570](https://github.com/homelab-0/agent-flow-kit/issues/570)) ([7913ea5](https://github.com/homelab-0/agent-flow-kit/commit/7913ea5a85d9bc920bdc2d486a8495d5fe412489))
* **pilot:** limit browser actions to the session that opened it ([#579](https://github.com/homelab-0/agent-flow-kit/issues/579)) ([014d20a](https://github.com/homelab-0/agent-flow-kit/commit/014d20ac0cb0510e4189fbe14323a29f9387b7da))
* **pilot:** manage listening sessions from the Linux panel ([#583](https://github.com/homelab-0/agent-flow-kit/issues/583)) ([5f9eeae](https://github.com/homelab-0/agent-flow-kit/commit/5f9eeaeda7aeb45b37f78d2aebec75747ebfecfb))
* **pilot:** manage the companion panel process on Linux ([#541](https://github.com/homelab-0/agent-flow-kit/issues/541)) ([cfcb4a3](https://github.com/homelab-0/agent-flow-kit/commit/cfcb4a3d5c3c32f1e584c3634a995c126728951c))
* **pilot:** measure time asleep for session time limits ([#538](https://github.com/homelab-0/agent-flow-kit/issues/538)) ([c6d5e4b](https://github.com/homelab-0/agent-flow-kit/commit/c6d5e4b2b87c65fc64ab401270a7e9ac1ad91c34))
* **pilot:** open the voice panel on Sway and Hyprland ([#602](https://github.com/homelab-0/agent-flow-kit/issues/602)) ([9f843ba](https://github.com/homelab-0/agent-flow-kit/commit/9f843ba84b3e71d4a3e4429018254c4073eb434a))
* **pilot:** open, read and scroll a verified search result ([#566](https://github.com/homelab-0/agent-flow-kit/issues/566)) ([c6d2ff1](https://github.com/homelab-0/agent-flow-kit/commit/c6d2ff191ec31ae6603026b78a0254bdf562ccc3))
* **pilot:** run a voice session under the tested Stop key ([#592](https://github.com/homelab-0/agent-flow-kit/issues/592)) ([81eb21a](https://github.com/homelab-0/agent-flow-kit/commit/81eb21adea869282cc741fb4a574a00b11ee0555))
* **pilot:** run the Wayland panel in its own process ([#572](https://github.com/homelab-0/agent-flow-kit/issues/572)) ([06a5ee3](https://github.com/homelab-0/agent-flow-kit/commit/06a5ee36c545a82098af69b2266bc722c32c4bb1))
* **pilot:** select local speech tools for one listening session ([#581](https://github.com/homelab-0/agent-flow-kit/issues/581)) ([ce87551](https://github.com/homelab-0/agent-flow-kit/commit/ce87551076ce5a6e5d059943f1d012726b9aa2f3))
* **pilot:** stop listening on mute and recheck the microphone on resume ([#580](https://github.com/homelab-0/agent-flow-kit/issues/580)) ([3aa16c5](https://github.com/homelab-0/agent-flow-kit/commit/3aa16c54532046f4f3049569567d831bf2b3f41f))
* **pilot:** submit one confirmed search through the page field ([#561](https://github.com/homelab-0/agent-flow-kit/issues/561)) ([1d8680a](https://github.com/homelab-0/agent-flow-kit/commit/1d8680a9ad65a5f9fc2a856fe5953ec0abd68b46))


### Fixes

* **pilot:** cancel guarded work if the stop shortcut loses its socket ([#510](https://github.com/homelab-0/agent-flow-kit/issues/510)) ([49a4051](https://github.com/homelab-0/agent-flow-kit/commit/49a40516750939c630f78bc6b3ec6e8deb6e8913))
* **pilot:** cancel pending clicks when a page question changes direction ([#596](https://github.com/homelab-0/agent-flow-kit/issues/596)) ([708018f](https://github.com/homelab-0/agent-flow-kit/commit/708018f0d157c293e1c4d1c736c250d477e85cb9))
* **pilot:** check permission again after a brief hold ([#550](https://github.com/homelab-0/agent-flow-kit/issues/550)) ([4f2ecc7](https://github.com/homelab-0/agent-flow-kit/commit/4f2ecc75632b78eb0018bf36d7be854a5f4a4b50))
* **pilot:** clear setup messages when listening starts ([#582](https://github.com/homelab-0/agent-flow-kit/issues/582)) ([225bec1](https://github.com/homelab-0/agent-flow-kit/commit/225bec1d69f48b5e1b14cbcd4cd47f980f266765))
* **pilot:** discard stalled recordings and separate microphone timeouts ([#518](https://github.com/homelab-0/agent-flow-kit/issues/518)) ([53fd4f0](https://github.com/homelab-0/agent-flow-kit/commit/53fd4f042e016356771bdd1a8f47aa5c055d110c))
* **pilot:** discard waiting browser commands when the connection closes ([#545](https://github.com/homelab-0/agent-flow-kit/issues/545)) ([b681735](https://github.com/homelab-0/agent-flow-kit/commit/b6817358e258da0a99cc14ca363870458a487bca))
* **pilot:** end listening permission before session cleanup ([#595](https://github.com/homelab-0/agent-flow-kit/issues/595)) ([6d4a3b5](https://github.com/homelab-0/agent-flow-kit/commit/6d4a3b5b2b8ca4bce386bfbac08d14a97cda2112))
* **pilot:** end readback when a remark ends in Stop ([#588](https://github.com/homelab-0/agent-flow-kit/issues/588)) ([e0e2599](https://github.com/homelab-0/agent-flow-kit/commit/e0e25993c637f64fc5f4a2a297998fe4adfd8e6c))
* **pilot:** exclude a failed speech model after a move or copy ([#585](https://github.com/homelab-0/agent-flow-kit/issues/585)) ([fbe4301](https://github.com/homelab-0/agent-flow-kit/commit/fbe4301694035995909f33ea8eddeec3e332a34c))
* **pilot:** explain why the browser or recorder could not start ([#600](https://github.com/homelab-0/agent-flow-kit/issues/600)) ([2b75805](https://github.com/homelab-0/agent-flow-kit/commit/2b7580536ba0edc0a872145aae557726afed6126))
* **pilot:** forget old results after Stop or missed speech ([#559](https://github.com/homelab-0/agent-flow-kit/issues/559)) ([844c20c](https://github.com/homelab-0/agent-flow-kit/commit/844c20c9962c168de967edba9cfd9886c985b99d))
* **pilot:** keep a recording on the microphone selected at the start ([#517](https://github.com/homelab-0/agent-flow-kit/issues/517)) ([1b08611](https://github.com/homelab-0/agent-flow-kit/commit/1b08611512737f6f18bdd588224c345906083252))
* **pilot:** keep a reported denial with the passage it qualifies ([#584](https://github.com/homelab-0/agent-flow-kit/issues/584)) ([0d17ce1](https://github.com/homelab-0/agent-flow-kit/commit/0d17ce12d1175a4dfbb9a95934cfe128a6dd6b4c))
* **pilot:** keep an earlier phrase from hiding a spoken Stop ([#601](https://github.com/homelab-0/agent-flow-kit/issues/601)) ([1bc8fe1](https://github.com/homelab-0/agent-flow-kit/commit/1bc8fe1f7eabe3220ef4a5cd5bd5c03f92c9dd65))
* **pilot:** keep article openings and skip fees in price quotes ([#536](https://github.com/homelab-0/agent-flow-kit/issues/536)) ([06c9120](https://github.com/homelab-0/agent-flow-kit/commit/06c9120aec6d1784720c1f3c1618d9320d3009c7))
* **pilot:** keep corrections with multi-sentence list items ([#597](https://github.com/homelab-0/agent-flow-kit/issues/597)) ([3bdb4fc](https://github.com/homelab-0/agent-flow-kit/commit/3bdb4fc29f88556fa728c61f68446655d1a2f217))
* **pilot:** keep nearby retractions in page summaries ([#535](https://github.com/homelab-0/agent-flow-kit/issues/535)) ([6e592e8](https://github.com/homelab-0/agent-flow-kit/commit/6e592e83264f8df7f7444aa37fbcbbca1c28380d))
* **pilot:** keep permission checks in force through holds and shutdown ([#548](https://github.com/homelab-0/agent-flow-kit/issues/548)) ([85ffccd](https://github.com/homelab-0/agent-flow-kit/commit/85ffccda836a8ba4910ecdaf0514dc94d2ef62f8))
* **pilot:** keep separate remarks out of search requests ([#527](https://github.com/homelab-0/agent-flow-kit/issues/527)) ([ca9a743](https://github.com/homelab-0/agent-flow-kit/commit/ca9a74325db930afca7f2b320254f1f2e9b9c69f))
* **pilot:** keep short approvals readable on small screens ([#568](https://github.com/homelab-0/agent-flow-kit/issues/568)) ([f63deb6](https://github.com/homelab-0/agent-flow-kit/commit/f63deb6c287abe0f97c19c9d48b1999365515bdb))
* **pilot:** keep the browser cleanup warning until the panel closes ([#603](https://github.com/homelab-0/agent-flow-kit/issues/603)) ([feb8ce8](https://github.com/homelab-0/agent-flow-kit/commit/feb8ce8a22143a70654aa72b091dd7f341d6607d))
* **pilot:** keep the first reason a browser action was refused ([#593](https://github.com/homelab-0/agent-flow-kit/issues/593)) ([ba66b74](https://github.com/homelab-0/agent-flow-kit/commit/ba66b74373c9b51d4e46ff3d37d94cb076cfade1))
* **pilot:** make more blank characters visible in approval prompts ([#523](https://github.com/homelab-0/agent-flow-kit/issues/523)) ([31b298e](https://github.com/homelab-0/agent-flow-kit/commit/31b298ebffca7f2c8310dd12d3a3598611549c07))
* **pilot:** mention whisper-cli when no speech model passed ([#590](https://github.com/homelab-0/agent-flow-kit/issues/590)) ([eac605b](https://github.com/homelab-0/agent-flow-kit/commit/eac605bb05a7530197aa3fd2f5b606ef64680232))
* **pilot:** recheck permission before each browser write ([#546](https://github.com/homelab-0/agent-flow-kit/issues/546)) ([7309079](https://github.com/homelab-0/agent-flow-kit/commit/7309079e491ce1a3c423ea4ab929fccb73b5d3b4))
* **pilot:** recheck the click target after a pause and disarm on failure ([#549](https://github.com/homelab-0/agent-flow-kit/issues/549)) ([242d1f4](https://github.com/homelab-0/agent-flow-kit/commit/242d1f48cfac1c9a4090d75052712c50c0d7adc7))
* **pilot:** recognize Stop after a correction or before a remark ([#537](https://github.com/homelab-0/agent-flow-kit/issues/537)) ([91d9bc8](https://github.com/homelab-0/agent-flow-kit/commit/91d9bc8598b6c9fa111592abc92f3758b60164f5))
* **pilot:** reject delayed presses in the next Stop key test ([#605](https://github.com/homelab-0/agent-flow-kit/issues/605)) ([2c3870d](https://github.com/homelab-0/agent-flow-kit/commit/2c3870d1f7e8259069b4836cece832ccda5eb670))
* **pilot:** reject incomplete replies and revoke undelivered approvals ([#531](https://github.com/homelab-0/agent-flow-kit/issues/531)) ([d37c6f9](https://github.com/homelab-0/agent-flow-kit/commit/d37c6f965e91e455f04347e0cb2b2ec8f93ecdc0))
* **pilot:** remember which Stop was heard during a readback ([#598](https://github.com/homelab-0/agent-flow-kit/issues/598)) ([729101a](https://github.com/homelab-0/agent-flow-kit/commit/729101a14868b662b48998ddd5feda59d190f3c9))
* **pilot:** restrict crash dumps before a voice session ([#604](https://github.com/homelab-0/agent-flow-kit/issues/604)) ([5656f62](https://github.com/homelab-0/agent-flow-kit/commit/5656f623351e46e2f2c61468208740e12ba0fa15))
* **pilot:** return caller cancellation after the listener shuts down ([#540](https://github.com/homelab-0/agent-flow-kit/issues/540)) ([905f19e](https://github.com/homelab-0/agent-flow-kit/commit/905f19e3f811285c8a5eca61d1529c01ff65789c))
* **pilot:** show leading, repeated and trailing spaces in approvals ([#556](https://github.com/homelab-0/agent-flow-kit/issues/556)) ([9af56c1](https://github.com/homelab-0/agent-flow-kit/commit/9af56c1c7bd603a21f96db12d24bb9e30ac4eea6))
* **pilot:** show repeated line breaks in the approval text ([#563](https://github.com/homelab-0/agent-flow-kit/issues/563)) ([453f67a](https://github.com/homelab-0/agent-flow-kit/commit/453f67a34aed311bf649f7e1f5919848ec7f6562))
* **pilot:** show the whole request before enabling Allow ([#565](https://github.com/homelab-0/agent-flow-kit/issues/565)) ([f6badb5](https://github.com/homelab-0/agent-flow-kit/commit/f6badb595864e48a2c1cffce970632820b377a98))
* **pilot:** show when the microphone is restarting or closing ([#591](https://github.com/homelab-0/agent-flow-kit/issues/591)) ([0a83659](https://github.com/homelab-0/agent-flow-kit/commit/0a83659e6a9bb291a1837c228933a85ec987923b))
* **pilot:** show when the Stop key has finished closing a session ([#594](https://github.com/homelab-0/agent-flow-kit/issues/594)) ([c9a524f](https://github.com/homelab-0/agent-flow-kit/commit/c9a524fe8c74f40a6c2d6de169e54a94cc301b3f))
* **pilot:** skip a press when another page has been allowed to load ([#554](https://github.com/homelab-0/agent-flow-kit/issues/554)) ([c93b655](https://github.com/homelab-0/agent-flow-kit/commit/c93b65519113873e484dc0a1329b4b599fe4127d))
* **pilot:** skip direct vendor usage checks during route review ([#505](https://github.com/homelab-0/agent-flow-kit/issues/505)) ([e931c28](https://github.com/homelab-0/agent-flow-kit/commit/e931c28120acb921aaf611cfd102c35ec8fa0808))
* **pilot:** stop a readback when a command follows its echo ([#573](https://github.com/homelab-0/agent-flow-kit/issues/573)) ([0f9a9a6](https://github.com/homelab-0/agent-flow-kit/commit/0f9a9a6100c10c68c8d011619bc671c2044f3e8a))
* **pilot:** stop pending work when mute cuts off speech ([#589](https://github.com/homelab-0/agent-flow-kit/issues/589)) ([98508f3](https://github.com/homelab-0/agent-flow-kit/commit/98508f37cd6ffbfb13469d0caaa83bd843e4122f))
* **pilot:** stop recording before waiting for transcription to finish ([#555](https://github.com/homelab-0/agent-flow-kit/issues/555)) ([99a8eb5](https://github.com/homelab-0/agent-flow-kit/commit/99a8eb56f08391e07d7c8a477bb9b3a82927c462))
* **pilot:** tie Start to the terms shown on the panel ([#560](https://github.com/homelab-0/agent-flow-kit/issues/560)) ([087ebc8](https://github.com/homelab-0/agent-flow-kit/commit/087ebc8eb5f1def9291ebcdfe0e8324ef1a3cd02))

## [0.47.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.46.0...v0.47.0) (2026-12-24)


### Features

* **pilot:** add benchmark-routed terminal conversations with optional speech ([#502](https://github.com/homelab-0/agent-flow-kit/issues/502)) ([a6d53a0](https://github.com/homelab-0/agent-flow-kit/commit/a6d53a0023178d2fd71d1dd61330f434bf948885))


### Fixes

* **core:** reduce sign-in cache contention during route discovery ([#501](https://github.com/homelab-0/agent-flow-kit/issues/501)) ([a5d2350](https://github.com/homelab-0/agent-flow-kit/commit/a5d2350960e3f1287ec3e6f38c3a058bc36a51f5))
* **pilot:** signal terminal readiness after discarding typeahead ([#504](https://github.com/homelab-0/agent-flow-kit/issues/504)) ([47cd397](https://github.com/homelab-0/agent-flow-kit/commit/47cd3973258c239f3f0850f236d9ff7598da4c06))

## [0.46.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.45.0...v0.46.0) (2026-12-24)


### Features

* **pilot:** choose local speech models by measured accuracy and latency ([#497](https://github.com/homelab-0/agent-flow-kit/issues/497)) ([e57379e](https://github.com/homelab-0/agent-flow-kit/commit/e57379e4e77fa733d39c4b5c92d36f335b4f5061)), refs [#496](https://github.com/homelab-0/agent-flow-kit/issues/496)

## [0.45.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.44.0...v0.45.0) (2026-12-23)


### Features

* **pilot:** transcribe locally and route one reviewed Writer draft through AFK ([#494](https://github.com/homelab-0/agent-flow-kit/issues/494)) ([870d020](https://github.com/homelab-0/agent-flow-kit/commit/870d02091c2c21df93e24338d30e0972838a95bd))

## [0.44.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.43.1...v0.44.0) (2026-12-23)


### Features

* **pilot:** compose a local note for review before opening Writer ([#491](https://github.com/homelab-0/agent-flow-kit/issues/491)) ([ad42349](https://github.com/homelab-0/agent-flow-kit/commit/ad42349318b614e2503cd032305f8e261776c6c1))

## [0.43.1](https://github.com/homelab-0/agent-flow-kit/compare/v0.43.0...v0.43.1) (2026-12-23)


### Fixes

* **pilot:** wait for Writer to switch controllers before verifying Print Preview ([#489](https://github.com/homelab-0/agent-flow-kit/issues/489)) ([6c7979b](https://github.com/homelab-0/agent-flow-kit/commit/6c7979b2e053e7b21cdbccd3e595b17e3c047999))

## [0.43.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.42.0...v0.43.0) (2026-12-23)


### Features

* **pilot:** control a temporary LibreOffice Writer window with local approvals ([#487](https://github.com/homelab-0/agent-flow-kit/issues/487)) ([2f1bc49](https://github.com/homelab-0/agent-flow-kit/commit/2f1bc4967fdf84bf1810a7a2b9df08407696447e)), refs [#486](https://github.com/homelab-0/agent-flow-kit/issues/486)

## [0.42.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.41.0...v0.42.0) (2026-12-23)


### Features

* **pilot:** exercise a local Ollama planner on isolated GTK windows ([#483](https://github.com/homelab-0/agent-flow-kit/issues/483)) ([cfeb1f3](https://github.com/homelab-0/agent-flow-kit/commit/cfeb1f3e7f3a2fceeb0cf747eef7fc11b9a49df7)), refs [#482](https://github.com/homelab-0/agent-flow-kit/issues/482)

## [0.41.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.40.0...v0.41.0) (2026-12-23)


### Features

* **pilot:** test a Linux global Stop shortcut in a temporary session ([#481](https://github.com/homelab-0/agent-flow-kit/issues/481)) ([ed6d8b0](https://github.com/homelab-0/agent-flow-kit/commit/ed6d8b05746b42251eef33fbb664ed04bb4ee584)), refs [#480](https://github.com/homelab-0/agent-flow-kit/issues/480)

## [0.40.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.39.0...v0.40.0) (2026-12-23)


### Features

* **pilot:** inspect one Linux window through read-only accessibility metadata ([#478](https://github.com/homelab-0/agent-flow-kit/issues/478)) ([a31ad9a](https://github.com/homelab-0/agent-flow-kit/commit/a31ad9a5a22f4490e9ee81d3f2ac29d6c83b4ae0)), refs [#477](https://github.com/homelab-0/agent-flow-kit/issues/477)

## [0.39.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.38.0...v0.39.0) (2026-12-23)


### Features

* **pilot:** add an internal desktop task controller for isolated drafts ([#473](https://github.com/homelab-0/agent-flow-kit/issues/473)) ([a9d722b](https://github.com/homelab-0/agent-flow-kit/commit/a9d722b7e3d5debe26ce6afcae9830042862f947)), refs [#472](https://github.com/homelab-0/agent-flow-kit/issues/472)


### Fixes

* **pilot:** revoke a pending approval when Stop races a route review ([#475](https://github.com/homelab-0/agent-flow-kit/issues/475)) ([430a86f](https://github.com/homelab-0/agent-flow-kit/commit/430a86f0ec0f305a60ffdc915440635c2036bfa1)), refs [#474](https://github.com/homelab-0/agent-flow-kit/issues/474)

## [0.38.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.37.0...v0.38.0) (2026-12-23)


### Features

* **pilot:** open a floating text companion with per-request route approval ([#470](https://github.com/homelab-0/agent-flow-kit/issues/470)) ([b3bf29a](https://github.com/homelab-0/agent-flow-kit/commit/b3bf29adba4064129db23c37807d1e092bc837dc)), refs [#469](https://github.com/homelab-0/agent-flow-kit/issues/469)

## [0.37.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.36.0...v0.37.0) (2026-12-21)


### Features

* **chat:** guide everyday tasks with plain language actions and explain agent choices ([#467](https://github.com/homelab-0/agent-flow-kit/issues/467)) ([0051085](https://github.com/homelab-0/agent-flow-kit/commit/0051085ce353757ab0d299f5d53f51035c8d3222))

## [0.36.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.35.0...v0.36.0) (2026-12-18)


### Features

* **router:** learn task specialties from checkout ratings and explain close picks ([#464](https://github.com/homelab-0/agent-flow-kit/issues/464)) ([ca7d9fb](https://github.com/homelab-0/agent-flow-kit/commit/ca7d9fb238b0027c586c2b510a1e4b3b5a45bdff))

## [0.35.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.34.0...v0.35.0) (2026-12-17)


### Features

* **router:** use checkout ratings to refine close picks and explain changes ([#460](https://github.com/homelab-0/agent-flow-kit/issues/460)) ([467dbf0](https://github.com/homelab-0/agent-flow-kit/commit/467dbf05055e39bcb44c7559b061c4341d5e9cea))

## [0.34.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.33.0...v0.34.0) (2026-12-17)


### Features

* **tui:** recap project activity and preview a route for the next step ([#457](https://github.com/homelab-0/agent-flow-kit/issues/457)) ([fd68244](https://github.com/homelab-0/agent-flow-kit/commit/fd68244684718943c2fd55a0d3f432575f2cc16a))

## [0.33.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.32.0...v0.33.0) (2026-12-16)


### Features

* **tui:** remember project checks, decisions and next steps across sessions ([#454](https://github.com/homelab-0/agent-flow-kit/issues/454)) ([a954ff7](https://github.com/homelab-0/agent-flow-kit/commit/a954ff7e337073b5d0b1672c1ed05a1c26ff120b))

## [0.32.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.31.0...v0.32.0) (2026-12-16)


### Features

* **tui:** discover project tests and run a local check without losing the draft ([#451](https://github.com/homelab-0/agent-flow-kit/issues/451)) ([d3f4c67](https://github.com/homelab-0/agent-flow-kit/commit/d3f4c676fe5726835c76e4312c74e1b1633eff27))

## [0.31.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.30.0...v0.31.0) (2026-12-16)


### Features

* **tui:** verify chat changes in disposable copies with one optional repair ([#448](https://github.com/homelab-0/agent-flow-kit/issues/448)) ([9f663bf](https://github.com/homelab-0/agent-flow-kit/commit/9f663bf02941c49fc65b2f2b28097f9357c8c873))

## [0.30.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.29.0...v0.30.0) (2026-12-15)


### Features

* **tui:** flag unsupported file and test claims with evidence and editable rechecks ([#445](https://github.com/homelab-0/agent-flow-kit/issues/445)) ([b35c705](https://github.com/homelab-0/agent-flow-kit/commit/b35c7054b128a863e250aa67a83c7397d1d3dc9f))

## [0.29.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.28.0...v0.29.0) (2026-12-15)


### Features

* **session:** continue local and gateway conversations on their original endpoint ([#440](https://github.com/homelab-0/agent-flow-kit/issues/440)) ([0c79736](https://github.com/homelab-0/agent-flow-kit/commit/0c7973693d08d9b4dfe52b2a62337f0a3161348d))
* **tui:** focus on the conversation and find commands by everyday actions ([#439](https://github.com/homelab-0/agent-flow-kit/issues/439)) ([0d509dd](https://github.com/homelab-0/agent-flow-kit/commit/0d509dde11efe758e8f264c29a5b59d182cf80f4))


### Fixes

* **tui:** show when a completed turn reports no tool activity ([#442](https://github.com/homelab-0/agent-flow-kit/issues/442)) ([37a1085](https://github.com/homelab-0/agent-flow-kit/commit/37a108556b196d9048d5c82b034f883180504da3))

## [0.28.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.27.0...v0.28.0) (2026-12-15)


### Features

* **tui:** guide the first conversation and keep iTerm2 logos and Esc visible ([#433](https://github.com/homelab-0/agent-flow-kit/issues/433)) ([2049361](https://github.com/homelab-0/agent-flow-kit/commit/2049361f1662707a535c2b2e3c5737d0ad37e73d))


### Fixes

* **context:** use the loaded Ollama model’s actual window for context warnings ([#435](https://github.com/homelab-0/agent-flow-kit/issues/435)) ([ba28ac6](https://github.com/homelab-0/agent-flow-kit/commit/ba28ac6f3b41d7246d792716f8fb8588977adbc2))
* **router:** stop blocked local and gateway pins from falling through to a CLI login ([#434](https://github.com/homelab-0/agent-flow-kit/issues/434)) ([d8b79b2](https://github.com/homelab-0/agent-flow-kit/commit/d8b79b252ad293c153481b5a0e6bac950c939142))

## [0.27.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.26.0...v0.27.0) (2026-12-14)


### Features

* **bench:** expand coding coverage and compare models with opt-in trials ([#430](https://github.com/homelab-0/agent-flow-kit/issues/430)) ([6c97dc7](https://github.com/homelab-0/agent-flow-kit/commit/6c97dc78d413e0ab1786d15bfff831f7ff12fc85))

## [0.26.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.25.0...v0.26.0) (2026-12-14)


### Features

* **bench:** match reported models and route to verified free offers ([#427](https://github.com/homelab-0/agent-flow-kit/issues/427)) ([e83bfd9](https://github.com/homelab-0/agent-flow-kit/commit/e83bfd9f10cb05bdd12722a3dd4c40e2aa4f3c23))

## [0.25.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.24.0...v0.25.0) (2026-12-14)


### Features

* **session:** resume from a private checkpoint in Flight Recorder ([#423](https://github.com/homelab-0/agent-flow-kit/issues/423)) ([4bc84eb](https://github.com/homelab-0/agent-flow-kit/commit/4bc84eb36b11b503f53db072024c435b44757ad2))

## [0.24.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.23.0...v0.24.0) (2026-12-14)


### Features

* **runs:** inspect task timelines and replay Autopilot policies with Flight Recorder ([#420](https://github.com/homelab-0/agent-flow-kit/issues/420)) ([484b468](https://github.com/homelab-0/agent-flow-kit/commit/484b4689b4977e666d83c58442832b4623ac6cdd))
* **session:** keep conversations continuous across measured context limits ([#419](https://github.com/homelab-0/agent-flow-kit/issues/419)) ([b172c3b](https://github.com/homelab-0/agent-flow-kit/commit/b172c3bdce130f094c6c8396ae86539110658e64))

## [0.23.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.22.0...v0.23.0) (2026-12-14)


### Features

* **autopilot:** verify fixes within a hard native plan start budget ([#415](https://github.com/homelab-0/agent-flow-kit/issues/415)) ([2a862ae](https://github.com/homelab-0/agent-flow-kit/commit/2a862ae5482a1322de76ea5011c25458e8d12f9c))

## [0.22.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.21.0...v0.22.0) (2026-12-14)


### Features

* **race:** route challengers using verified consensus history and preview decisions ([#412](https://github.com/homelab-0/agent-flow-kit/issues/412)) ([8b44b52](https://github.com/homelab-0/agent-flow-kit/commit/8b44b523d33ab0596a02e93894beac259e4c51d7))

## [0.21.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.20.1...v0.21.0) (2026-12-14)


### Features

* **race:** review blind pairs in a terminal inbox and compare their final patches ([#409](https://github.com/homelab-0/agent-flow-kit/issues/409)) ([fbed35a](https://github.com/homelab-0/agent-flow-kit/commit/fbed35a9ef9c02515d579ef7cf1e4ed9880ceec4))

## [0.20.1](https://github.com/homelab-0/agent-flow-kit/compare/v0.20.0...v0.20.1) (2026-12-14)


### Fixes

* **race:** protect adaptive starts and verified patch review in the inbox ([#406](https://github.com/homelab-0/agent-flow-kit/issues/406)) ([b785670](https://github.com/homelab-0/agent-flow-kit/commit/b7856709da1c768deefa8b0f3d0d49d9a8667c6b))

## [0.20.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.19.0...v0.20.0) (2026-12-14)


### Features

* **race:** offer an adaptive challenger after repeatable patch failures ([#404](https://github.com/homelab-0/agent-flow-kit/issues/404)) ([1146cda](https://github.com/homelab-0/agent-flow-kit/commit/1146cda143239de8abc3329530c06d5d76850a71))

## [0.19.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.18.0...v0.19.0) (2026-12-14)


### Features

* **race:** judge randomized patches before revealing the agents ([#401](https://github.com/homelab-0/agent-flow-kit/issues/401)) ([47881aa](https://github.com/homelab-0/agent-flow-kit/commit/47881aaa83c35bf59369ab2e3455467648b57a1f))
* **routing:** learn from repeated checkout-specific verification ([#400](https://github.com/homelab-0/agent-flow-kit/issues/400)) ([543aa3d](https://github.com/homelab-0/agent-flow-kit/commit/543aa3d2b26674b25ba7f8c632546084abda16ef))

## [0.18.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.17.0...v0.18.0) (2026-12-14)


### Features

* **runs:** recover a background patch on another CLI's plan ([#397](https://github.com/homelab-0/agent-flow-kit/issues/397)) ([d9a4d22](https://github.com/homelab-0/agent-flow-kit/commit/d9a4d22d6b0adddfb763d1c7acb58d82e39e7043))


### Fixes

* **queue:** shared plan slots survive PID reuse, stale locks and clock skew ([#393](https://github.com/homelab-0/agent-flow-kit/issues/393)) ([70620fc](https://github.com/homelab-0/agent-flow-kit/commit/70620fc351a7a75804ba9582733dedb63a8c411c))
* **runs:** prove applies only the patch it checked, and always cleans up ([#392](https://github.com/homelab-0/agent-flow-kit/issues/392)) ([c4bde40](https://github.com/homelab-0/agent-flow-kit/commit/c4bde40d674bd21c43823a927d7e25447eb29342))
* **serve:** agent keys fit a tool loop and read every SSE stream ([#394](https://github.com/homelab-0/agent-flow-kit/issues/394)) ([d3050cf](https://github.com/homelab-0/agent-flow-kit/commit/d3050cfef43f0926c7734c07e37aa76bf7fc3f54))

## [0.17.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.16.0...v0.17.0) (2026-12-13)


### Features

* **runs:** compare a trusted check before and after a patch ([#390](https://github.com/homelab-0/agent-flow-kit/issues/390)) ([b436409](https://github.com/homelab-0/agent-flow-kit/commit/b4364092b76587348738ddfe1c56da83074a53f4))


### Fixes

* **race:** detect check rewrites and bound log reads ([#391](https://github.com/homelab-0/agent-flow-kit/issues/391)) ([f738c3a](https://github.com/homelab-0/agent-flow-kit/commit/f738c3a1310b389c1124fca487205fc73bb135ed))
* **worktree:** preserve existing branches and live worktrees on collisions ([#387](https://github.com/homelab-0/agent-flow-kit/issues/387)) ([389602f](https://github.com/homelab-0/agent-flow-kit/commit/389602f2a2ac14727630a5ebcb834308457cc4a4))

## [0.16.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.15.0...v0.16.0) (2026-12-13)


### Features

* **queue:** share plan start and concurrency limits across headless runs ([#381](https://github.com/homelab-0/agent-flow-kit/issues/381)) ([d0b5547](https://github.com/homelab-0/agent-flow-kit/commit/d0b5547c8f3118b85c17c7209992cd8ec55990b9))
* **runs:** trace saved composer turns across CLI switches and rollovers ([#382](https://github.com/homelab-0/agent-flow-kit/issues/382)) ([aa98536](https://github.com/homelab-0/agent-flow-kit/commit/aa98536f62af84fcde54b1774bf7b44e7e342f3d))
* **serve:** add direct inference for agent loops with scoped keys ([#380](https://github.com/homelab-0/agent-flow-kit/issues/380)) ([5169510](https://github.com/homelab-0/agent-flow-kit/commit/51695106f296ec0f815e44f055f19147ff82028e))


### Fixes

* **mcp:** update retained jobs before signaling completion ([#385](https://github.com/homelab-0/agent-flow-kit/issues/385)) ([4fc92f1](https://github.com/homelab-0/agent-flow-kit/commit/4fc92f1e01090be7eed663a816e079d8eb8050a4))

## [0.15.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.14.1...v0.15.0) (2026-12-11)


### Features

* **hermes:** afk hermes connect, and stop Hermes taking over the CLIs' logins ([#375](https://github.com/homelab-0/agent-flow-kit/issues/375)) ([381b5b5](https://github.com/homelab-0/agent-flow-kit/commit/381b5b5b9d2c65ac8d1b476f60f1fead3fac99f4))
* **host:** sign a CLI in from another machine ([#377](https://github.com/homelab-0/agent-flow-kit/issues/377)) ([62afb00](https://github.com/homelab-0/agent-flow-kit/commit/62afb004db694bd6a03240c973bbcd47ffdde943))
* **local:** afk local gpu shows how busy each GPU is and who holds it ([#368](https://github.com/homelab-0/agent-flow-kit/issues/368)) ([10a8678](https://github.com/homelab-0/agent-flow-kit/commit/10a8678a42d09f97062eb7a445f3fe901677b5f9))
* **local:** hold local models per run, let them go when idle, start stopped servers on route ([#371](https://github.com/homelab-0/agent-flow-kit/issues/371)) ([23772c6](https://github.com/homelab-0/agent-flow-kit/commit/23772c61c0206a03ba58de0d464c5df8ea98025c))
* **local:** route around a busy GPU and let idle vLLM sleep ([#372](https://github.com/homelab-0/agent-flow-kit/issues/372)) ([fc8dfec](https://github.com/homelab-0/agent-flow-kit/commit/fc8dfecb36f6b75cbc5565e32ec49f79da3f240b))
* **local:** time model loads and route quick tasks around cold loads ([#370](https://github.com/homelab-0/agent-flow-kit/issues/370)) ([1590c07](https://github.com/homelab-0/agent-flow-kit/commit/1590c076d5b71b7bffcb3bb95f43bc171a306c18))
* **mcp:** know Hermes as a caller and let second_opinion take not_vendor ([#373](https://github.com/homelab-0/agent-flow-kit/issues/373)) ([5133a8a](https://github.com/homelab-0/agent-flow-kit/commit/5133a8a935c309b90cc704dc0c6d2b5c80e1735a))
* **mcp:** start a run without waiting and read its answer with run_result ([#374](https://github.com/homelab-0/agent-flow-kit/issues/374)) ([3749e50](https://github.com/homelab-0/agent-flow-kit/commit/3749e507288b8c49e8803883c840dcc70b3aa319))
* remote sign-in from the web UI, the TUI and afk harness login --remote ([#379](https://github.com/homelab-0/agent-flow-kit/issues/379)) ([dff9765](https://github.com/homelab-0/agent-flow-kit/commit/dff97655a94127eec0a4b8994a4e4b54f0cf798d))


### Fixes

* **hermes:** connect switches on a server saved off, refuses --dir with answer mode ([#378](https://github.com/homelab-0/agent-flow-kit/issues/378)) ([1e6a1bc](https://github.com/homelab-0/agent-flow-kit/commit/1e6a1bc2abb20919e710f701c3a0d33824e4ad0b))

## [0.14.1](https://github.com/homelab-0/agent-flow-kit/compare/v0.14.0...v0.14.1) (2026-12-09)


### Fixes

* **local:** don't call a model too big when shared memory is only in use ([#366](https://github.com/homelab-0/agent-flow-kit/issues/366)) ([be822f6](https://github.com/homelab-0/agent-flow-kit/commit/be822f6c7c89a2f51ffd24ea9e10a1522229c6bf))

## [0.14.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.13.0...v0.14.0) (2026-12-09)


### Features

* **local:** add Strata, KoboldCpp, Lemonade and MLX engines, and engine URLs ([#363](https://github.com/homelab-0/agent-flow-kit/issues/363)) ([0b88853](https://github.com/homelab-0/agent-flow-kit/commit/0b88853688556a10cb7f544f45828dddfe0edebb))
* **local:** choose where model lists come from, with Hugging Face first ([#361](https://github.com/homelab-0/agent-flow-kit/issues/361)) ([9adb889](https://github.com/homelab-0/agent-flow-kit/commit/9adb88908f67fb57a2c42aa897571d3d0b7a0990))
* **local:** list LM Studio's staff picks as a model source ([#364](https://github.com/homelab-0/agent-flow-kit/issues/364)) ([b799994](https://github.com/homelab-0/agent-flow-kit/commit/b799994399286825965d04b6939b5e07c1ad0ba4))
* **local:** read shared GPU memory on Macs, AMD integrated GPUs and Windows ([#359](https://github.com/homelab-0/agent-flow-kit/issues/359)) ([e8cea02](https://github.com/homelab-0/agent-flow-kit/commit/e8cea0211d92eef44470a434d37245f53cdb02da))
* **tui:** show a model's family logo on unnamed gateways and local model rows ([#360](https://github.com/homelab-0/agent-flow-kit/issues/360)) ([241277d](https://github.com/homelab-0/agent-flow-kit/commit/241277d01fa5f9cb42364e46d317281ccd4b91c8))


### Fixes

* **local:** polish sweep for local models, logos and mistyped commands ([#365](https://github.com/homelab-0/agent-flow-kit/issues/365)) ([d40cf6a](https://github.com/homelab-0/agent-flow-kit/commit/d40cf6a4b087faf9fa05a88b17cb541d5b81d9a5))

## [0.13.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.12.0...v0.13.0) (2026-12-08)


### Features

* **local:** afk local bench measures speed on this machine ([#354](https://github.com/homelab-0/agent-flow-kit/issues/354)) ([2094484](https://github.com/homelab-0/agent-flow-kit/commit/209448423692b83dee90aac1f57807678e333ff0))
* **local:** bench LM Studio models, show servers AFK started, testing fixes ([#356](https://github.com/homelab-0/agent-flow-kit/issues/356)) ([c6a85b7](https://github.com/homelab-0/agent-flow-kit/commit/c6a85b78ed2c34f97275ba7a87c3fe6365a6cfc6))
* **local:** install and run Ollama and llama.cpp engines ([#349](https://github.com/homelab-0/agent-flow-kit/issues/349)) ([7bfeec7](https://github.com/homelab-0/agent-flow-kit/commit/7bfeec72f4a525ba631251b48d3f73b775206f35))
* **local:** LM Studio engine with install, server control and lms get ([#355](https://github.com/homelab-0/agent-flow-kit/issues/355)) ([8accd57](https://github.com/homelab-0/agent-flow-kit/commit/8accd57aacf4ffd86b4f6e9562f9ee28bd16fb45))
* **local:** pull models into Ollama and llama.cpp and check they fit ([#350](https://github.com/homelab-0/agent-flow-kit/issues/350)) ([218fd86](https://github.com/homelab-0/agent-flow-kit/commit/218fd865f1671dcbbb2c652693e4d24bf30d5863))
* **local:** read this machine's hardware for local models ([#345](https://github.com/homelab-0/agent-flow-kit/issues/345)) ([25015eb](https://github.com/homelab-0/agent-flow-kit/commit/25015ebee26fe121c718fe5df34ec6b6c0e49c9f))
* **local:** run catalog recipes in containers ([#351](https://github.com/homelab-0/agent-flow-kit/issues/351)) ([b480ad6](https://github.com/homelab-0/agent-flow-kit/commit/b480ad6f28ddd9e957a68ee40ba14153f9b88c89))
* **local:** run vLLM recipes natively in a per-release uv environment ([#352](https://github.com/homelab-0/agent-flow-kit/issues/352)) ([0639dda](https://github.com/homelab-0/agent-flow-kit/commit/0639dda3a5ee32d20a630256d13b614f61226fd3))
* **local:** search Hugging Face for GGUF models and estimate each quantization's fit ([#353](https://github.com/homelab-0/agent-flow-kit/issues/353)) ([f714d12](https://github.com/homelab-0/agent-flow-kit/commit/f714d1200e7f94f74cc167407d54ae7cb4a6e2db))
* **local:** show which models fit this machine, from the Local AI registry's recipes ([#348](https://github.com/homelab-0/agent-flow-kit/issues/348)) ([bd7187f](https://github.com/homelab-0/agent-flow-kit/commit/bd7187fe154d32ab9acce342ac3b995822cef4f6))
* **usage:** read usage on business, team and enterprise plans ([#357](https://github.com/homelab-0/agent-flow-kit/issues/357)) ([be69a58](https://github.com/homelab-0/agent-flow-kit/commit/be69a58da9990d979421b0ddc449bb1d9f223a77))


### Fixes

* **local:** follow-ups from the local model testing ([#358](https://github.com/homelab-0/agent-flow-kit/issues/358)) ([f049b85](https://github.com/homelab-0/agent-flow-kit/commit/f049b85ddab60f7e405115b9c8e0442c1d246cfe))
* **local:** show when the machine was read, and fit This machine on narrow screens ([#347](https://github.com/homelab-0/agent-flow-kit/issues/347)) ([b1b1eed](https://github.com/homelab-0/agent-flow-kit/commit/b1b1eed903adb01a9abfb3ff067e0ca74b4629ac))

## [0.12.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.11.1...v0.12.0) (2026-12-06)


### Features

* **safety:** afk safety, the account safety report ([#334](https://github.com/homelab-0/agent-flow-kit/issues/334)) ([f35c58e](https://github.com/homelab-0/agent-flow-kit/commit/f35c58e1fcd54eb0f6438a3f135e8f815b855f06))


### Fixes

* afk pack panic, Config tab trust checks, moving the default gateway, --harness refusals ([#336](https://github.com/homelab-0/agent-flow-kit/issues/336)) ([8c9c5c7](https://github.com/homelab-0/agent-flow-kit/commit/8c9c5c73f22cc63c491c899a57356280491c2812))
* **agy:** one-shot ask and read-only no longer edit files or write a plan ([#340](https://github.com/homelab-0/agent-flow-kit/issues/340)) ([2099f05](https://github.com/homelab-0/agent-flow-kit/commit/2099f050ff5d8aa59113e0206fd9f1cc76edcba8))
* ask Grok again once its saved token has run out ([#337](https://github.com/homelab-0/agent-flow-kit/issues/337)) ([2534fc0](https://github.com/homelab-0/agent-flow-kit/commit/2534fc032e2929c75756426cae6d98d43e9e1398))
* keep the synced benchmark catalog beside AFK_CONFIG's file ([#338](https://github.com/homelab-0/agent-flow-kit/issues/338)) ([86fa3f9](https://github.com/homelab-0/agent-flow-kit/commit/86fa3f96dc06d11bdcd22eb3239901cc6770a189))
* remaining caches follow AFK_CONFIG, Claude answer mode without plan mode ([#344](https://github.com/homelab-0/agent-flow-kit/issues/344)) ([e6ba7d0](https://github.com/homelab-0/agent-flow-kit/commit/e6ba7d084b7d61a46c0b207c25857d7b958d7d4b))
* **report:** count a run on a model you named on its CLI's plan ([#335](https://github.com/homelab-0/agent-flow-kit/issues/335)) ([fbb16cc](https://github.com/homelab-0/agent-flow-kit/commit/fbb16cccf493e92416ed1a8c3652947873cd617a))
* **route:** a model named alone doesn't start a CLI on its API key ([#330](https://github.com/homelab-0/agent-flow-kit/issues/330)) ([a41eb84](https://github.com/homelab-0/agent-flow-kit/commit/a41eb847a5d153246814fc07edc7d08a4992463f))
* **serve:** answer-only Claude runs no longer stall on requests that need tools ([#331](https://github.com/homelab-0/agent-flow-kit/issues/331)) ([9d8ec81](https://github.com/homelab-0/agent-flow-kit/commit/9d8ec812a0334babe96c0d68e6c42b2fee0c9738))
* **serve:** answer-only Codex runs save no session ([#343](https://github.com/homelab-0/agent-flow-kit/issues/343)) ([d2e0ae7](https://github.com/homelab-0/agent-flow-kit/commit/d2e0ae7f526d66885ea8b9d316e9aa5e12ac27df))
* **serve:** default model name, stopped runs, unknown paths, Claude's empty folders ([#339](https://github.com/homelab-0/agent-flow-kit/issues/339)) ([8c2314c](https://github.com/homelab-0/agent-flow-kit/commit/8c2314c609236b01bd83cffcb73df7faa14904f1))
* usage display, afk harness sign-in words, MCP cursor, Codex 0.174 answer mode ([#342](https://github.com/homelab-0/agent-flow-kit/issues/342)) ([e2269fa](https://github.com/homelab-0/agent-flow-kit/commit/e2269faf8e8d095048eb3b46ee6772f9e1c687a0))

## [0.11.1](https://github.com/homelab-0/agent-flow-kit/compare/v0.11.0...v0.11.1) (2026-12-04)


### Fixes

* **web:** make short stretches of readings visible on the Plans timeline ([#328](https://github.com/homelab-0/agent-flow-kit/issues/328)) ([3c36f6e](https://github.com/homelab-0/agent-flow-kit/commit/3c36f6edbbbb8e05df2f5678bfdc53cff2e68499))

## [0.11.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.10.0...v0.11.0) (2026-12-04)


### Features

* **host:** afk host runs AFK in the background: queued runs, usage readings and a local API ([#326](https://github.com/homelab-0/agent-flow-kit/issues/326)) ([54a1c62](https://github.com/homelab-0/agent-flow-kit/commit/54a1c62ae685447b6e289a691bd303621af5cdb9))
* **runs:** every run keeps its steps as it goes, and afk runs follow shows them live ([#325](https://github.com/homelab-0/agent-flow-kit/issues/325)) ([cd65d98](https://github.com/homelab-0/agent-flow-kit/commit/cd65d98dcc90f72a764cbea97f52e7e13ab12a5e))
* **usage:** a plan card for every signed-in CLI, and per-model limits like Claude's weekly Fable one ([#321](https://github.com/homelab-0/agent-flow-kit/issues/321)) ([4ab4a0c](https://github.com/homelab-0/agent-flow-kit/commit/4ab4a0c1a800640fc5f8c5ce4ac93a0f1ac9f9d8))
* **web:** a web UI for runs, plan limits and settings, served by afk host ([#327](https://github.com/homelab-0/agent-flow-kit/issues/327)) ([9b26c3d](https://github.com/homelab-0/agent-flow-kit/commit/9b26c3dfe25c25853a6dd50c396cda300bab9c42))


### Fixes

* **harness:** real sign-in checks for every CLI, Copilot through gh ([#320](https://github.com/homelab-0/agent-flow-kit/issues/320)) ([6db8ef3](https://github.com/homelab-0/agent-flow-kit/commit/6db8ef36de637ce651945f71702a2ddd69c07702))
* **router:** quick tasks run light and low, and a prompt naming an MCP server goes where it is ([#324](https://github.com/homelab-0/agent-flow-kit/issues/324)) ([c3cfc57](https://github.com/homelab-0/agent-flow-kit/commit/c3cfc574433b5996db77dcafd7926cfac348b9ac))
* **usage:** Plans view scrolls with the chosen card, plus small fixes from the forge test ([#323](https://github.com/homelab-0/agent-flow-kit/issues/323)) ([7c71768](https://github.com/homelab-0/agent-flow-kit/commit/7c7176867bbd7d1fd86afce4a0d1f4443e8d1b25))

## [0.10.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.9.4...v0.10.0) (2026-12-03)


### Features

* afk secret import and doctor; MCP and benchmark keys take any reference ([#301](https://github.com/homelab-0/agent-flow-kit/issues/301)) ([0de4050](https://github.com/homelab-0/agent-flow-kit/commit/0de4050878ce0e2afd849bca7f4c59648985b7a2))
* afk sessions and afk attach list and open every session AFK started ([#319](https://github.com/homelab-0/agent-flow-kit/issues/319)) ([01dda58](https://github.com/homelab-0/agent-flow-kit/commit/01dda5801ea09bc8adcbd0b1f24222180fea2c39))
* AFK's own secret store on the OS keychain ([#300](https://github.com/homelab-0/agent-flow-kit/issues/300)) ([5557d08](https://github.com/homelab-0/agent-flow-kit/commit/5557d086d94cb0c2a42e9bb93cf73ce068ac39f3))
* **bench:** gateway models AFK knows take leaderboard scores by name ([#314](https://github.com/homelab-0/agent-flow-kit/issues/314)) ([13a2b92](https://github.com/homelab-0/agent-flow-kit/commit/13a2b9242cedf8c1f18ef830ef9ca53b53c7830e))
* context meter for conversations, and Claude Code kept from compacting ([#305](https://github.com/homelab-0/agent-flow-kit/issues/305)) ([c5bd2ea](https://github.com/homelab-0/agent-flow-kit/commit/c5bd2ea98048f910946960655e9739180fd0aca0))
* **gateway:** AFK learns what each gateway model is and costs, and routes to the ones it knows ([#313](https://github.com/homelab-0/agent-flow-kit/issues/313)) ([19d209c](https://github.com/homelab-0/agent-flow-kit/commit/19d209cef9b6011dbbd52cff35f2b1116df9a2e8))
* **harness:** skills, MCP, files, settings and extensions for every supported CLI ([#302](https://github.com/homelab-0/agent-flow-kit/issues/302)) ([968357c](https://github.com/homelab-0/agent-flow-kit/commit/968357cd5eff8032964f708919eb85a139223944))
* hide handed-over keys in run output, and keep a copy of an afk serve key on request ([#307](https://github.com/homelab-0/agent-flow-kit/issues/307)) ([a99d802](https://github.com/homelab-0/agent-flow-kit/commit/a99d8028f17c88ad1008ab17acb6d3987b663fdc))
* remove MCP servers and skills, Grok and Pi files, and pin any model a gateway lists ([#299](https://github.com/homelab-0/agent-flow-kit/issues/299)) ([de5383f](https://github.com/homelab-0/agent-flow-kit/commit/de5383fe6d1c6d058d08d0c9439668afe8f89848))
* **secret:** encrypted vault for machines with no keychain ([#303](https://github.com/homelab-0/agent-flow-kit/issues/303)) ([a2054cd](https://github.com/homelab-0/agent-flow-kit/commit/a2054cd0b34bb5b7890b66a4d7139cfa5aceb31a))
* **secret:** vault:// references for HashiCorp Vault and OpenBao; 1Password service accounts ([#304](https://github.com/homelab-0/agent-flow-kit/issues/304)) ([7b804fd](https://github.com/homelab-0/agent-flow-kit/commit/7b804fde0fb5191b70ccfec5124161c1a3ce9431))
* start a fresh session when a conversation's context passes a threshold ([#306](https://github.com/homelab-0/agent-flow-kit/issues/306)) ([b7b15ef](https://github.com/homelab-0/agent-flow-kit/commit/b7b15efef6de98d07ba3cd16f40e1cb28c1d2090))


### Fixes

* **bench:** a sync says why an LMArena board is offline, and that earlier scores are kept ([#317](https://github.com/homelab-0/agent-flow-kit/issues/317)) ([861adc2](https://github.com/homelab-0/agent-flow-kit/commit/861adc2a0eac130c4cf3e408797fbf8f1064778a))
* **cli:** afk help &lt;command&gt; and a subcommand's --help show help; the Config filter matches labels ([#308](https://github.com/homelab-0/agent-flow-kit/issues/308)) ([7840b08](https://github.com/homelab-0/agent-flow-kit/commit/7840b08518344fc511dac75134f72ab0a8745867))
* **gateway:** a gateway model AFK can't price shows its cost as unknown, not free ([#312](https://github.com/homelab-0/agent-flow-kit/issues/312)) ([223ec3e](https://github.com/homelab-0/agent-flow-kit/commit/223ec3e1b6c8f74688ecf236de8b4b44b6cd2928))
* **gateway:** a one-shot run through a gateway gives up on a refused request in seconds ([#310](https://github.com/homelab-0/agent-flow-kit/issues/310)) ([79f7490](https://github.com/homelab-0/agent-flow-kit/commit/79f749031d90c274be5968c8746c10cf0f38c409))
* **gateway:** a pinned gateway model on a set-aside gateway says so, not sent to the CLI's own sign-in ([#311](https://github.com/homelab-0/agent-flow-kit/issues/311)) ([8d6a631](https://github.com/homelab-0/agent-flow-kit/commit/8d6a63192ef8e5ab9e64e42031f555788690b702))
* **gateway:** gateway models get leaderboard scores by id and release date; the Config cost row steps past "as reported" ([#315](https://github.com/homelab-0/agent-flow-kit/issues/315)) ([5070a7a](https://github.com/homelab-0/agent-flow-kit/commit/5070a7a9ca32f619b743cc44fb91815af2209521))
* mistyped pack and hooks commands error out, gateway pins run on the gateway, estimates say so ([#298](https://github.com/homelab-0/agent-flow-kit/issues/298)) ([17e6b6e](https://github.com/homelab-0/agent-flow-kit/commit/17e6b6e2a4894b1785463c80cf5707d15c12bfd5))
* **route:** check a held gateway model's cost again on every turn ([#318](https://github.com/homelab-0/agent-flow-kit/issues/318)) ([4ee5a81](https://github.com/homelab-0/agent-flow-kit/commit/4ee5a81a6faf07f3c5388ed8ea1e9f506b0c64f7))
* **secret:** release the store's lock before a change returns; afk mcp add takes any token reference ([#309](https://github.com/homelab-0/agent-flow-kit/issues/309)) ([7cdf3e8](https://github.com/homelab-0/agent-flow-kit/commit/7cdf3e81096b035d8514d2d2e99f64a2d5f9c987))
* **state:** AFK_STATE_DIR no longer moves your state into the folder it names ([#316](https://github.com/homelab-0/agent-flow-kit/issues/316)) ([23507e2](https://github.com/homelab-0/agent-flow-kit/commit/23507e24c94132cca8d78d14ffe3b6209c540899))
* **tui:** tabs opened from the composer get their action results, and columns keep a gap ([#296](https://github.com/homelab-0/agent-flow-kit/issues/296)) ([a446a75](https://github.com/homelab-0/agent-flow-kit/commit/a446a75d71edfbd2bac3fdf49029cd5a7693a1f3))

## [0.9.4](https://github.com/homelab-0/agent-flow-kit/compare/v0.9.3...v0.9.4) (2026-12-01)


### Fixes

* **gateway:** add a gateway with its key, and route to gateways that need one ([#294](https://github.com/homelab-0/agent-flow-kit/issues/294)) ([93d30c6](https://github.com/homelab-0/agent-flow-kit/commit/93d30c6b9e41fb1de00b756d72e4f47016f83d26))

## [0.9.3](https://github.com/homelab-0/agent-flow-kit/compare/v0.9.2...v0.9.3) (2026-12-01)


### Fixes

* **tui:** image logos for every CLI, tags instead of blobs, and afk logos ([#291](https://github.com/homelab-0/agent-flow-kit/issues/291)) ([a2ca052](https://github.com/homelab-0/agent-flow-kit/commit/a2ca0524f2a2d6b938139a02ad70aff68524315e))
* **tui:** keep the tag readable under iTerm2 images; afk logos sizes Sixel like the TUI ([#293](https://github.com/homelab-0/agent-flow-kit/issues/293)) ([79e9446](https://github.com/homelab-0/agent-flow-kit/commit/79e9446a5713a27d89c8fb8569d99819a89ef42e))

## [0.9.2](https://github.com/homelab-0/agent-flow-kit/compare/v0.9.1...v0.9.2) (2026-12-01)


### Fixes

* **release:** publish npm packages by local path, not GitHub shorthand ([#289](https://github.com/homelab-0/agent-flow-kit/issues/289)) ([668adf3](https://github.com/homelab-0/agent-flow-kit/commit/668adf3eaec5152f1114fdda8cf20d4e236ba56e))

## [0.9.1](https://github.com/homelab-0/agent-flow-kit/compare/v0.9.0...v0.9.1) (2026-12-01)


### Fixes

* **release:** publish the npm wrapper only once every platform package downloads ([#286](https://github.com/homelab-0/agent-flow-kit/issues/286)) ([2763e40](https://github.com/homelab-0/agent-flow-kit/commit/2763e400fc048add4585754d20c32aa8acf06a8e))
* **tui:** logo images in Warp, VS Code and JetBrains; tags where no images show ([#288](https://github.com/homelab-0/agent-flow-kit/issues/288)) ([2cd1e1f](https://github.com/homelab-0/agent-flow-kit/commit/2cd1e1fa1a7bc077debb5dbed6b9a1935a2c08bb))

## [0.9.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.8.0...v0.9.0) (2026-12-01)


### Features

* **acp:** AFK's routes in the editor's model picker, and turn usage ([#269](https://github.com/homelab-0/agent-flow-kit/issues/269)) ([1d7fffa](https://github.com/homelab-0/agent-flow-kit/commit/1d7fffa3129d2189c1ad49d55b9b9455e97a46ef))
* **advise:** which of your CLI's own models a sub-agent should use ([#270](https://github.com/homelab-0/agent-flow-kit/issues/270)) ([3bd6152](https://github.com/homelab-0/agent-flow-kit/commit/3bd6152f9b91e4fe911f51bb772ddc14468788bf))
* **assist:** optional assist model with fast and reasoning slots, and afk assist shorten ([#279](https://github.com/homelab-0/agent-flow-kit/issues/279)) ([542705d](https://github.com/homelab-0/agent-flow-kit/commit/542705d45559c6c1f36123445c045c6441a34eca))
* **harness:** adopt the MCP servers, skills and files your CLIs already have ([#276](https://github.com/homelab-0/agent-flow-kit/issues/276)) ([83c7327](https://github.com/homelab-0/agent-flow-kit/commit/83c73270833438a0272d219f63d5b52047c48617))
* **harness:** each CLI's own files and settings, edited where the CLI keeps them ([#274](https://github.com/homelab-0/agent-flow-kit/issues/274)) ([4fe410d](https://github.com/homelab-0/agent-flow-kit/commit/4fe410d18b32d3418aa1c5fb282f553f027186a2))
* **harness:** list each CLI's hooks, plugins and commands, and switch them in place ([#277](https://github.com/homelab-0/agent-flow-kit/issues/277)) ([6e91488](https://github.com/homelab-0/agent-flow-kit/commit/6e9148881aaf1e13698b0ec50927bd38e665ced7))
* **insights:** check your CLIs against best practices and sum runs by kind of task ([#278](https://github.com/homelab-0/agent-flow-kit/issues/278)) ([73e4b6c](https://github.com/homelab-0/agent-flow-kit/commit/73e4b6c3c3e94e8a2ca5ae4c2fc788c042e321a8))
* one state folder and neutral gateway names ([#264](https://github.com/homelab-0/agent-flow-kit/issues/264)) ([3b60b52](https://github.com/homelab-0/agent-flow-kit/commit/3b60b527a89fe9597b37d6358a3ee490c22c169b))
* **serve:** POST /v1/afk/advise answers which model a sub-agent should use ([#275](https://github.com/homelab-0/agent-flow-kit/issues/275)) ([20be3bd](https://github.com/homelab-0/agent-flow-kit/commit/20be3bdd0ad3e21a292b9f437b9b41f76cc289c6))
* **tui:** report AFK's state to the terminal tab, keep the tab's identity from headless CLIs ([#268](https://github.com/homelab-0/agent-flow-kit/issues/268)) ([80ebf06](https://github.com/homelab-0/agent-flow-kit/commit/80ebf064e3fe36f31efc00f00395c3e0459f8cba))


### Fixes

* **assist:** read a gateway key from any secret reference ([#285](https://github.com/homelab-0/agent-flow-kit/issues/285)) ([65c9b45](https://github.com/homelab-0/agent-flow-kit/commit/65c9b4559e7c65148918499313b575f631dc682d))
* **assist:** status says when no local engine has the model ([#283](https://github.com/homelab-0/agent-flow-kit/issues/283)) ([3cb11e6](https://github.com/homelab-0/agent-flow-kit/commit/3cb11e6334d1e69dafc41e12a57ad4f9d2dd24b2))
* **cli:** don't run a single unknown word as a prompt ([#281](https://github.com/homelab-0/agent-flow-kit/issues/281)) ([29d1f12](https://github.com/homelab-0/agent-flow-kit/commit/29d1f127c5817ece0970aa22ecd62818144c7838))
* **extensions:** keep a file hidden while the entry that loads it is off ([#282](https://github.com/homelab-0/agent-flow-kit/issues/282)) ([56b9fc1](https://github.com/homelab-0/agent-flow-kit/commit/56b9fc1c3cede6441c76464966c46946fbe68bb6))
* **harness:** list Codex hooks and plugins, read OpenCode tui.json, keep JSON key order ([#280](https://github.com/homelab-0/agent-flow-kit/issues/280)) ([bc39528](https://github.com/homelab-0/agent-flow-kit/commit/bc3952825cbc8a5575acfefe4e40f35691972e93))
* **serve:** list local embedding models, say when a model is a chat model ([#284](https://github.com/homelab-0/agent-flow-kit/issues/284)) ([59f5134](https://github.com/homelab-0/agent-flow-kit/commit/59f513491a249bc8df806a211c782ab2709efad0))
* **tui:** long card notice wraps to the card; update --all says when newer is unknown ([#273](https://github.com/homelab-0/agent-flow-kit/issues/273)) ([d3d2f41](https://github.com/homelab-0/agent-flow-kit/commit/d3d2f416dd4976465bdc123f3dbe32f9da284177))
* **tui:** sign-in on a CLI without one, hint width, cancelled sign-in, harness --help ([#265](https://github.com/homelab-0/agent-flow-kit/issues/265)) ([05e4735](https://github.com/homelab-0/agent-flow-kit/commit/05e47351e544df8081966f5013c7009abd8ebbea))
* **update:** explain mise's new-package refusal and offer to approve afk alone ([#267](https://github.com/homelab-0/agent-flow-kit/issues/267)) ([1ae2abe](https://github.com/homelab-0/agent-flow-kit/commit/1ae2abe4126a126f0c77958516fa103839f166a9))

## [0.8.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.7.0...v0.8.0) (2026-11-30)


### ⚠ BREAKING CHANGES

* **mcp:** bearer = "op://..." in mcp.toml is no longer supported. Export the token, use bearer = "env:NAME" and run afk mcp sync.

### Features

* /second, a read-only review from another vendor ([#246](https://github.com/homelab-0/agent-flow-kit/issues/246)) ([0114437](https://github.com/homelab-0/agent-flow-kit/commit/01144376c0363b06cc82c993ef8e6f37347eb4e0))
* afk acp, AFK as an agent for editors that speak ACP ([#252](https://github.com/homelab-0/agent-flow-kit/issues/252)) ([382ad4c](https://github.com/homelab-0/agent-flow-kit/commit/382ad4c7a587eb468fc9878318459e809991a0e0))
* afk mcp serve, AFK as an MCP server for the CLI you are in ([#251](https://github.com/homelab-0/agent-flow-kit/issues/251)) ([219bec9](https://github.com/homelab-0/agent-flow-kit/commit/219bec9f21d4237345cd1dd1411a9cf872ac75e5))
* afk race, the same task on two vendors at once ([#243](https://github.com/homelab-0/agent-flow-kit/issues/243)) ([2fc9f70](https://github.com/homelab-0/agent-flow-kit/commit/2fc9f708d20211913e6f0786d81434f70620bf43))
* afk report, a month on your plans ([#248](https://github.com/homelab-0/agent-flow-kit/issues/248)) ([46f1910](https://github.com/homelab-0/agent-flow-kit/commit/46f191040334320efd12a3768cf901948eaebbcc))
* **bg:** afk queue and per-plan limits on unattended runs ([#256](https://github.com/homelab-0/agent-flow-kit/issues/256)) ([87be844](https://github.com/homelab-0/agent-flow-kit/commit/87be844882afc61095326fd57ca7321ff4fe3b00))
* **bg:** background runs with afk bg ([#254](https://github.com/homelab-0/agent-flow-kit/issues/254)) ([94c1568](https://github.com/homelab-0/agent-flow-kit/commit/94c15681d8bb7e4664f04488796be9b91011a187))
* hooks, your own commands on AFK's events ([#249](https://github.com/homelab-0/agent-flow-kit/issues/249)) ([243e565](https://github.com/homelab-0/agent-flow-kit/commit/243e5650cc1e6607b604fb181e0f0663fac40e54))
* packs, someone else's route rules and leaderboards from git ([#250](https://github.com/homelab-0/agent-flow-kit/issues/250)) ([4ece1a5](https://github.com/homelab-0/agent-flow-kit/commit/4ece1a53034e40a34bba8fa43297b2e65670b1bb))
* **serve:** tool calling through afk serve ([#253](https://github.com/homelab-0/agent-flow-kit/issues/253)) ([0e704c1](https://github.com/homelab-0/agent-flow-kit/commit/0e704c12630afae4e714d05d5b640287c446124c))
* your own leaderboard (afk bench mine) ([#247](https://github.com/homelab-0/agent-flow-kit/issues/247)) ([5195ef3](https://github.com/homelab-0/agent-flow-kit/commit/5195ef317526a07dec50fe2402d116081f4bcbd7))


### Fixes

* **cli:** a mistyped pack add or hooks add is an error, never a prompt ([#259](https://github.com/homelab-0/agent-flow-kit/issues/259)) ([a166421](https://github.com/homelab-0/agent-flow-kit/commit/a1664219e253c456be06c081dfbb0d148846d7aa))
* **codex:** MCP tool calls work in ask and auto; long steps wrap ([#244](https://github.com/homelab-0/agent-flow-kit/issues/244)) ([c4cc8a5](https://github.com/homelab-0/agent-flow-kit/commit/c4cc8a5cd0acba56a7b5e77be62e75b8b2ba7de7))
* **harness:** count a mise shim only when mise downloaded its tool ([#261](https://github.com/homelab-0/agent-flow-kit/issues/261)) ([aed7697](https://github.com/homelab-0/agent-flow-kit/commit/aed7697829fe165919fb84762e6ac9a391599621))
* **mcp:** remove the 1Password MCP bridge ([#255](https://github.com/homelab-0/agent-flow-kit/issues/255)) ([ac0e837](https://github.com/homelab-0/agent-flow-kit/commit/ac0e83711bdb325df9f145c395cc1e7a465ce9cc))
* **permissions:** a repo's stricter permissions.default caps afk race and afk bg's default mode ([#263](https://github.com/homelab-0/agent-flow-kit/issues/263)) ([f745f86](https://github.com/homelab-0/agent-flow-kit/commit/f745f86b03d91c490e8729ca8cb5b6872ed05a0f))
* **serve:** a harness key refuses a model named for another CLI ([#258](https://github.com/homelab-0/agent-flow-kit/issues/258)) ([5bb025d](https://github.com/homelab-0/agent-flow-kit/commit/5bb025dcdb13671c7916e30e2bfc958d59d90c16))
* show only models and plans this machine can use ([#257](https://github.com/homelab-0/agent-flow-kit/issues/257)) ([8903eec](https://github.com/homelab-0/agent-flow-kit/commit/8903eece46f0585271fa925cc0baf7d59570443a))
* **tui:** tab never closes afk status; clearer server address note; isolate pending packs in tests ([#260](https://github.com/homelab-0/agent-flow-kit/issues/260)) ([107118f](https://github.com/homelab-0/agent-flow-kit/commit/107118fe05712d111699eb4cfbf1fe6ae827391f))
* **worktree:** a CLI with no edits mode runs in auto inside a race or bg run's own worktree ([#262](https://github.com/homelab-0/agent-flow-kit/issues/262)) ([7d8d20c](https://github.com/homelab-0/agent-flow-kit/commit/7d8d20c161ac9985737018cf020de621c5b46eb7))

## [0.7.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.6.0...v0.7.0) (2026-11-29)


### Features

* **mcp:** op:// tokens through an MCP bridge, and afk mcp add ([#240](https://github.com/homelab-0/agent-flow-kit/issues/240)) ([81f1ea3](https://github.com/homelab-0/agent-flow-kit/commit/81f1ea3444835801f84495db4f92d67e61be020a))
* served calls that edit work in a worktree of their own ([#239](https://github.com/homelab-0/agent-flow-kit/issues/239)) ([e5a1cc7](https://github.com/homelab-0/agent-flow-kit/commit/e5a1cc792c445a23b7136cc70d1cb19762fb5f6b))


### Fixes

* afk update runs the mise upgrade itself ([#241](https://github.com/homelab-0/agent-flow-kit/issues/241)) ([ef37a1e](https://github.com/homelab-0/agent-flow-kit/commit/ef37a1e1ecbd7df633e0bd476a6fc9b81ecba602))

## [0.6.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.5.0...v0.6.0) (2026-11-29)


### Features

* /switch moves a conversation to another CLI with a handoff note ([#238](https://github.com/homelab-0/agent-flow-kit/issues/238)) ([08933f5](https://github.com/homelab-0/agent-flow-kit/commit/08933f5663ef3b6ce7cf69ce77fdcd32227cd3d9))
* a CLI that runs on an API key is a pay-per-token route ([#232](https://github.com/homelab-0/agent-flow-kit/issues/232)) ([076e508](https://github.com/homelab-0/agent-flow-kit/commit/076e508bcf247025cb10876c2e9b94c11d75b2d7))
* a spent plan's extra usage is a last-resort route ([#236](https://github.com/homelab-0/agent-flow-kit/issues/236)) ([c958f41](https://github.com/homelab-0/agent-flow-kit/commit/c958f41a7ad98c92ab7adbe10afab0ec512c3660))
* afk harness add installs a CLI the way its vendor says to ([#233](https://github.com/homelab-0/agent-flow-kit/issues/233)) ([a79225b](https://github.com/homelab-0/agent-flow-kit/commit/a79225bc1822fc028e324be0e6a152bfa7abb10d))
* conversations in AFK, with follow-ups on the same CLI session ([#230](https://github.com/homelab-0/agent-flow-kit/issues/230)) ([4136db3](https://github.com/homelab-0/agent-flow-kit/commit/4136db35ad4de85b913de105c4d320b1a54b1220))
* install script, and afk update for it ([#226](https://github.com/homelab-0/agent-flow-kit/issues/226)) ([df731b5](https://github.com/homelab-0/agent-flow-kit/commit/df731b575243707e77fd99440d314249b7e6834a))
* limit alerts and a status line for your plans ([#222](https://github.com/homelab-0/agent-flow-kit/issues/222)) ([8b55537](https://github.com/homelab-0/agent-flow-kit/commit/8b5553729244a5f61824d1d2b5142f3cf48cb354))
* one set of project instructions ([#225](https://github.com/homelab-0/agent-flow-kit/issues/225)) ([84c8906](https://github.com/homelab-0/agent-flow-kit/commit/84c8906bb4c49ff444e3784752fc72ebc3b98807))
* route rules ([#224](https://github.com/homelab-0/agent-flow-kit/issues/224)) ([00a6feb](https://github.com/homelab-0/agent-flow-kit/commit/00a6feb642aca8f18c98f08d869853ad9daec02e))
* **serve:** embeddings, passed on to a local engine ([#235](https://github.com/homelab-0/agent-flow-kit/issues/235)) ([9bfa11b](https://github.com/homelab-0/agent-flow-kit/commit/9bfa11be0985be40dad82f3c71eac5ec8079adbb))


### Fixes

* **alerts:** no guessed windows, stale figures or lost alerts ([#229](https://github.com/homelab-0/agent-flow-kit/issues/229)) ([42c5e1f](https://github.com/homelab-0/agent-flow-kit/commit/42c5e1f68dcb8fa8641bd96c0abef050133ad9a7))
* **instructions:** keep writes inside the project and never lose an edit ([#228](https://github.com/homelab-0/agent-flow-kit/issues/228)) ([03fbbad](https://github.com/homelab-0/agent-flow-kit/commit/03fbbad3b201f1949b132761fa69ba8d6cd7201f))
* route rules hold for pins, symlinks, subfolders and --repo ([#227](https://github.com/homelab-0/agent-flow-kit/issues/227)) ([6db7b75](https://github.com/homelab-0/agent-flow-kit/commit/6db7b75d0c905a3a746f4f948170798881cab854))
* **serve:** calls with no folder can't read your files ([#234](https://github.com/homelab-0/agent-flow-kit/issues/234)) ([7498b48](https://github.com/homelab-0/agent-flow-kit/commit/7498b485db614bddb8fbc0b1eadb2fa6dea99146))
* **tui:** the copilot row shows the GitHub Copilot mark ([#231](https://github.com/homelab-0/agent-flow-kit/issues/231)) ([0340d64](https://github.com/homelab-0/agent-flow-kit/commit/0340d64c87e012c26deb8fc5211d9b8877e73ca8))

## [0.5.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.4.0...v0.5.0) (2026-11-28)


### Features

* add afk update, Config switches, and the OpenCode and Pi logos ([#204](https://github.com/homelab-0/agent-flow-kit/issues/204)) ([75f6195](https://github.com/homelab-0/agent-flow-kit/commit/75f6195cc2f7c78efc48bade490526f48724758d))
* **bench:** blend SWE-bench, Aider and your own leaderboards into scores ([#213](https://github.com/homelab-0/agent-flow-kit/issues/213)) ([f4ed469](https://github.com/homelab-0/agent-flow-kit/commit/f4ed4691052a529a518b7dfa841b0ec2b90f9bbd))
* **harness:** say when a plan has no 5-hour limit, and add afk harness scan ([#207](https://github.com/homelab-0/agent-flow-kit/issues/207)) ([0a0dd84](https://github.com/homelab-0/agent-flow-kit/commit/0a0dd8494b624bc71fa1e690b3ace248b73a433b))
* **local:** find KoboldCpp, Xinference, LMDeploy, TabbyAPI, Docker Model Runner, Lemonade and Strata ([#215](https://github.com/homelab-0/agent-flow-kit/issues/215)) ([a912ca7](https://github.com/homelab-0/agent-flow-kit/commit/a912ca7440a67322fb0226c60829f10d4c035170))
* **mcp:** import servers from your CLIs and redesign the MCP tab ([#211](https://github.com/homelab-0/agent-flow-kit/issues/211)) ([c5967f6](https://github.com/homelab-0/agent-flow-kit/commit/c5967f64fcaf2e63ad8d6b2946afa26b69425e91))
* **serve:** API keys and afk serve, so a gateway can route through AFK ([#218](https://github.com/homelab-0/agent-flow-kit/issues/218)) ([396c237](https://github.com/homelab-0/agent-flow-kit/commit/396c2371c47effac2763e8108c2d072df9c67b24))
* **tui:** API tab for keys and afk serve, and afk serve start ([#219](https://github.com/homelab-0/agent-flow-kit/issues/219)) ([9eb7be5](https://github.com/homelab-0/agent-flow-kit/commit/9eb7be52dec8967de594d9c8ae3433a9e0f5e95a))
* **tui:** call the Usage engines view Gateways & local models ([#217](https://github.com/homelab-0/agent-flow-kit/issues/217)) ([446fba8](https://github.com/homelab-0/agent-flow-kit/commit/446fba8fcfc22549e92c960d1374ab403c9eba94))
* **tui:** logos for every gateway kind and local engine ([#214](https://github.com/homelab-0/agent-flow-kit/issues/214)) ([40ce5b6](https://github.com/homelab-0/agent-flow-kit/commit/40ce5b621bf77326a01d39f8b0bbbd5c7b77a9f1))
* **tui:** redesign the Harnesses tab with discovery and every logo ([#208](https://github.com/homelab-0/agent-flow-kit/issues/208)) ([34b86dd](https://github.com/homelab-0/agent-flow-kit/commit/34b86dd23de9c3ff671a72caac24c3a6d557dbc0))
* **tui:** redesign the Skills tab with a scope column and a detail box ([#209](https://github.com/homelab-0/agent-flow-kit/issues/209)) ([b1f8ef9](https://github.com/homelab-0/agent-flow-kit/commit/b1f8ef9de1ccdd63f0fba56920a47206912062be))
* **tui:** show the tabs everywhere, add a command menu and palette, update every CLI from AFK ([#206](https://github.com/homelab-0/agent-flow-kit/issues/206)) ([e082a32](https://github.com/homelab-0/agent-flow-kit/commit/e082a329b234a2930601ef81180f8572d8958d07))
* **tui:** split Benchmarks into leaderboard, sources and why AFK picks ([#212](https://github.com/homelab-0/agent-flow-kit/issues/212)) ([6899192](https://github.com/homelab-0/agent-flow-kit/commit/6899192637086013fc5714190015425c1611ad83))
* **tui:** turn the Runs tab into Usage with plan cards and run history ([#210](https://github.com/homelab-0/agent-flow-kit/issues/210)) ([7b06fa3](https://github.com/homelab-0/agent-flow-kit/commit/7b06fa393ba57025d8debb7050ad708d42eab5ca))


### Fixes

* **local:** Strata is a normal engine with its own logo ([#216](https://github.com/homelab-0/agent-flow-kit/issues/216)) ([3cb4a94](https://github.com/homelab-0/agent-flow-kit/commit/3cb4a948e853776d4d7f0afac5dbaa6d0b1738b0))
* **serve:** report a refused request in seconds, and keep --dry-run from running -p ([#220](https://github.com/homelab-0/agent-flow-kit/issues/220)) ([120c49c](https://github.com/homelab-0/agent-flow-kit/commit/120c49ce1e32bbd5acb856ded25eef914a552c2a))

## [0.4.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.3.0...v0.4.0) (2026-11-28)


### Features

* **harness:** ask each CLI for its plan, models and usage ([#200](https://github.com/homelab-0/agent-flow-kit/issues/200)) ([3a3593f](https://github.com/homelab-0/agent-flow-kit/commit/3a3593fd4e64f0b419a1f8d85d223bc70c02d39b))
* **harness:** read usage for Antigravity, and for Claude and Grok on opt-in ([#203](https://github.com/homelab-0/agent-flow-kit/issues/203)) ([632200d](https://github.com/homelab-0/agent-flow-kit/commit/632200d8ad9a38c83d7612c20aa881904ee142c2))
* **tui:** reopen the last run's session in its CLI with /open ([#201](https://github.com/homelab-0/agent-flow-kit/issues/201)) ([d78faa9](https://github.com/homelab-0/agent-flow-kit/commit/d78faa9184cb8ee815e0142727ba219b208c9f61))

## [0.3.0](https://github.com/homelab-0/agent-flow-kit/compare/v0.2.0...v0.3.0) (2026-11-28)


### Features

* **tui:** add an MCP server or a skill from its tab ([#194](https://github.com/homelab-0/agent-flow-kit/issues/194)) ([02ed6cc](https://github.com/homelab-0/agent-flow-kit/commit/02ed6cc2cabab4720069e7605241f2b9545f5069))
* **tui:** add, change and remove gateways from the Config tab ([b9308db](https://github.com/homelab-0/agent-flow-kit/commit/b9308dbd9a4e4d623313eac36dbd2ce6649545b9))
* **tui:** change settings from the Config tab ([31a0633](https://github.com/homelab-0/agent-flow-kit/commit/31a0633b00f8982cad711c47a08aab790425e90c))
* **tui:** run a task inside AFK and show the answer ([0ca685f](https://github.com/homelab-0/agent-flow-kit/commit/0ca685f41de161f1dab6d5a6598fe5366166a7df))
* **tui:** say how old a reported usage figure is ([8abe09a](https://github.com/homelab-0/agent-flow-kit/commit/8abe09a6ad28349a64145417b4f66e2d541f514c))
* **tui:** stay in AFK after a CLI session ends ([48bc87e](https://github.com/homelab-0/agent-flow-kit/commit/48bc87ea2f4235b38e0bc892364e481872b22ffe))


### Fixes

* **harness:** take sign-in state from each CLI's own status command ([f242306](https://github.com/homelab-0/agent-flow-kit/commit/f2423069f7901991c4af125a13a1eb38bc5850f3))
* **router:** show plan usage only when the CLI reported it ([4d1ee8d](https://github.com/homelab-0/agent-flow-kit/commit/4d1ee8dde2a67aded44e245718456eb4f77e9130))
* **router:** stop guessing plan tiers and drop homelab wording from the catalog ([57cf6aa](https://github.com/homelab-0/agent-flow-kit/commit/57cf6aaa9433b7939c30fbe54a3826f30f9d8435))
