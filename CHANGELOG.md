# Changelog

## [0.1.0](https://github.com/vietz-dev/pixshar/compare/v0.0.31...v0.1.0) (2027-01-02)


### Features

* add a gated German storefront preview ([df08aca](https://github.com/vietz-dev/pixshar/commit/df08aca85fac7a337042457e80af95f345cc7744))
* add durable usage metering and local metrics ([8b73f2c](https://github.com/vietz-dev/pixshar/commit/8b73f2cf5aef8ae0c88c6eb494cff2e05590c462))
* add hosted album ownership and private sharing ([e59484c](https://github.com/vietz-dev/pixshar/commit/e59484cea575a36a96a24bb0c0f7730302669b32))
* add one-time Stripe Checkout for album purchases ([3a40317](https://github.com/vietz-dev/pixshar/commit/3a4031798952f8b7bc16a68726a4930151d2fac4))
* add paid album entitlements and expiry ([e61f0fd](https://github.com/vietz-dev/pixshar/commit/e61f0fd4577634edcefc5a4a0d5d2b598b1584c7))
* **albums:** edit album details and preview without the guest password ([c8bede8](https://github.com/vietz-dev/pixshar/commit/c8bede8ad105c016c4b73755b3353972a43f850d))
* make Laravel Go the standalone Pixshar application ([05ea4d0](https://github.com/vietz-dev/pixshar/commit/05ea4d0bc38149372a75ad953a7542e8b3e3cede))
* prepare Pixshar for Fly.io ([3223ea1](https://github.com/vietz-dev/pixshar/commit/3223ea1d17f5db6c4ad05323a4594292b2c1bcc9))
* replace Changesets with release-please ([60aa390](https://github.com/vietz-dev/pixshar/commit/60aa3902e4639c6100127e2fcc2f2eef21401417))
* verify and promote production images from CI ([b333ca0](https://github.com/vietz-dev/pixshar/commit/b333ca0591d0b3762ab96febace01ab5b23b2cc6))
* **web:** add Chakra UI v3 foundation and migrate login page ([5b86dff](https://github.com/vietz-dev/pixshar/commit/5b86dff27fb01f1a8ced5d437387cce8ef699ff3))
* **web:** migrate the admin event detail page to Chakra UI ([ec75f8b](https://github.com/vietz-dev/pixshar/commit/ec75f8b18f0505e2c617ae58ea6aeef103b6c651))
* **web:** migrate the admin list, new-event form and tools page ([518d235](https://github.com/vietz-dev/pixshar/commit/518d235f165aec118ac870031e0f9c55b98e2222))
* **web:** migrate the download flow to Chakra UI ([5e82104](https://github.com/vietz-dev/pixshar/commit/5e821041615eea4ccbc3430a7f4eff6bb639e9a5))
* **web:** migrate the guest gallery flow to Chakra UI ([6432d0a](https://github.com/vietz-dev/pixshar/commit/6432d0a9fe9054b5704f1901391aa3693592e8c8))
* **web:** move toasts to Chakra and finish the migration cleanup ([3887e09](https://github.com/vietz-dev/pixshar/commit/3887e095bba6b35f01a905787dfcb098a55191cb))


### Bug Fixes

* **archives:** enable owner album downloads ([6d1b563](https://github.com/vietz-dev/pixshar/commit/6d1b563c9fb071370da75efb867d36d195ef2edf))
* explain failed downloads and keep the full-size view open after a delete ([93480f7](https://github.com/vietz-dev/pixshar/commit/93480f7c1a98fe15f7850a43c6fdc72c23c7efdc))
* **gallery:** keep correct unlocks out of the guess limit ([2bb34b6](https://github.com/vietz-dev/pixshar/commit/2bb34b6aeaefa836d0e1f2d3b719d0ca687212e0))
* handle upload selection and status edge cases ([196a3bc](https://github.com/vietz-dev/pixshar/commit/196a3bc1075adad51f120c2e48da639141ee0b59))
* keep a guest's open photo in place and drop deleted ones ([957ef2e](https://github.com/vietz-dev/pixshar/commit/957ef2e8297d476f1e67c9a6acda4de38401ccbc))
* keep Garage photo objects private ([310e910](https://github.com/vietz-dev/pixshar/commit/310e910b5cfe7ee926f3e811c19bc295dce1c818))
* keep photo order and original file names ([7123ca4](https://github.com/vietz-dev/pixshar/commit/7123ca4a0c804396495bcb0c3edd1211aad4adc1))
* keep typed hyphens in share links and explain unusable ones ([779c476](https://github.com/vietz-dev/pixshar/commit/779c47624b0d262b5ba7de7b11d3b35ffb903a27))
* keep umlauts and never suggest an empty share link ([7fd6113](https://github.com/vietz-dev/pixshar/commit/7fd611342f9c13afdc53b400b89c9cdb822f328d))
* let refused guests back in and translate error messages ([4ee1ec9](https://github.com/vietz-dev/pixshar/commit/4ee1ec9d96987b8f7d080dd7eb1a52789cbec2ea))
* limit bulk photo actions to the photos on screen ([98714a7](https://github.com/vietz-dev/pixshar/commit/98714a7f862cf0eeefaa58cdbcc912b4be66a808))
* limit upload starts per guest instead of per album ([7529e3b](https://github.com/vietz-dev/pixshar/commit/7529e3baed44e66f6529adba8976adec50c47091))
* mark positively identified truncated photos as failed ([c0d7963](https://github.com/vietz-dev/pixshar/commit/c0d7963bf8b6bb9c6cc774f84c85a366e115f9a3))
* process photos by their detected format ([944215c](https://github.com/vietz-dev/pixshar/commit/944215cafeb4ec62cf8e5b84f87c9f31fd40bd5d))
* rebuild album ZIPs after photographer changes ([86811f6](https://github.com/vietz-dev/pixshar/commit/86811f601147cb46de89e41e644d3787b9b63a01))
* renew expired photo upload links ([e17419f](https://github.com/vietz-dev/pixshar/commit/e17419f6af7c5720d9dd1b08ab22c1908513c1d2))
* say when a gallery link is dead and free live-update connections ([c0371f9](https://github.com/vietz-dev/pixshar/commit/c0371f92a3e6bb1d3d87a3f17d62b3d9a70d29ee))
* show readable album field errors ([e142cda](https://github.com/vietz-dev/pixshar/commit/e142cda94a98b985b2bc4ea2f43f01aa152f9e35))
* stop uploads leaving false notices and ask before one is left ([f672cf9](https://github.com/vietz-dev/pixshar/commit/f672cf9b94894e249abb9ead0ddb0c5472f32d6a))
* upload photos dropped on the owner album page ([c8226a7](https://github.com/vietz-dev/pixshar/commit/c8226a7b927aabe98a4c61443c66e41f19a0eb5a))
* **upload:** show a failure mark when photos fail to upload ([6736989](https://github.com/vietz-dev/pixshar/commit/6736989fb8bad7d893138a4e22c792a99a3fbf36))
* **upload:** show what remains when uploads stop ([4d179ec](https://github.com/vietz-dev/pixshar/commit/4d179ec0d85883ed0558c6ff83c33c1d5f0eedd1))
* wait and retry by itself when an upload start is refused ([bdd5066](https://github.com/vietz-dev/pixshar/commit/bdd506681cf124150f9af4dce897fda26fd99753))
