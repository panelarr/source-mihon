# Changelog

## [0.1.1](https://github.com/panelarr/source-mihon/compare/v0.1.0...v0.1.1) (2026-12-28)


### Features

* **mihon:** apply webview_url to mihon-source ([dbd7692](https://github.com/panelarr/source-mihon/commit/dbd7692227a72064accadf71a86e362310c4c43a))
* **mihon:** set mihon-source's WebView browser from the configuration ([4b71111](https://github.com/panelarr/source-mihon/commit/4b7111133f9a190f05f9718875e800dbef64c880))
* pass compat_ids through on sources and package sources ([a7a304b](https://github.com/panelarr/source-mihon/commit/a7a304b187828f5a32ae24ccabc7e66872a4ba48))
* pass compat_ids through on sources and package sources ([9ab3f8b](https://github.com/panelarr/source-mihon/commit/9ab3f8b7cb4874751fed4b5bddd7a5707bb0bbdb))


### Bug Fixes

* **deps:** bump the Go toolchain to go1.27.4 ([00329da](https://github.com/panelarr/source-mihon/commit/00329da9ba83e298ceac24b58c0e4de1e7be473e))
* **deps:** bump x/net, x/sys, x/text and the Go toolchain to 1.27.5 ([5df217c](https://github.com/panelarr/source-mihon/commit/5df217c7fdabec9879e27ce39627d4a226f39477))
* **deps:** bump x/net, x/sys, x/text and the Go toolchain to 1.27.5 ([ebe1426](https://github.com/panelarr/source-mihon/commit/ebe142641546665cf1da6cc689ba2e3c00230dac))
* don't resend a call mihon-source hasn't answered in time ([80f7e71](https://github.com/panelarr/source-mihon/commit/80f7e71953ebfe2b500af4e12865e31f49c378b7))
* **mihon:** keep the webview_url pattern valid in browsers ([ff2da6a](https://github.com/panelarr/source-mihon/commit/ff2da6abb0860e9c2bff1d58f03394c53e0f7d30))
* **mihon:** uninstalling a package that isn't installed answers OK ([28d4b79](https://github.com/panelarr/source-mihon/commit/28d4b798f7ffd51a1237e3ae841954b7d5bfc23b))
* only transport failures mean mihon-source can't be reached ([0ae14f4](https://github.com/panelarr/source-mihon/commit/0ae14f49dcebf7c272e74bd52bd858c8ab34ead2))
* only transport failures mean mihon-source can't be reached ([e9a8000](https://github.com/panelarr/source-mihon/commit/e9a8000bab6296e0f3241ca036cf299cc94e9134))
* resend changing calls only after a dial failure, and wait longer for downloads ([1ca141b](https://github.com/panelarr/source-mihon/commit/1ca141bd8407ead70c67b12ec84d37a722116b73))
* resend changing calls only after a dial failure, and wait longer for downloads ([ee046b8](https://github.com/panelarr/source-mihon/commit/ee046b8ec26dabc56198cccb9353a5813550777d))

## 0.1.0 (2026-11-09)


### Features

* **config:** a title and description on every configuration field ([cc57126](https://github.com/panelarr/source-mihon/commit/cc571261bb86604090a76d510a8b6c1171d30424))
* declare a separate image budget ([f709407](https://github.com/panelarr/source-mihon/commit/f7094071163e3c121caa5b8142fcb9de073d8fc6))
* extensions as packages, and languages ([b5dbae0](https://github.com/panelarr/source-mihon/commit/b5dbae002f2e9710a162a9ec5d2a96f7b72241c1))
* jobs, health checks and their schedule over mihon-source ([466cbf4](https://github.com/panelarr/source-mihon/commit/466cbf49d95333f2510add6f12ebd8a11c32efb5))
* origins, package details and reload over mihon-source ([7be5a70](https://github.com/panelarr/source-mihon/commit/7be5a702148898537d35131f43af04205db16515))
* pass GetNetworkProfile through, and an instance_id covering mihon-source ([eb60687](https://github.com/panelarr/source-mihon/commit/eb6068772004b039adbe2857f93a6f4c6ce8a74d))
* plugin.sync says when there's nothing to keep ([1e087cb](https://github.com/panelarr/source-mihon/commit/1e087cb4a99c7c90087dd20485898d1297d79dda))
* serve mihon-source's sources as a Panelarr source plugin ([c16adaf](https://github.com/panelarr/source-mihon/commit/c16adaf6a6dcaaade3b72470f0c02133ff94bd63))


### Bug Fixes

* build against source-api's package calls ([e8cfe2c](https://github.com/panelarr/source-mihon/commit/e8cfe2c7d79a05e38f150002038fc156bb87545e))
* build with Go 1.27.3 and gate CodeQL on public repositories ([b67f0f3](https://github.com/panelarr/source-mihon/commit/b67f0f3dd0643a6f04c6da2ffb42e178f14ddf66))
* build with Go 1.27.3 and gate CodeQL on public repositories ([7970c29](https://github.com/panelarr/source-mihon/commit/7970c298717d19aea44964554043e8e538d7996b))
* **stores:** name the store, not mihon-source, when a store fails ([6bcb288](https://github.com/panelarr/source-mihon/commit/6bcb28855192b94f452937f5f450f5d75bdd22e8))
