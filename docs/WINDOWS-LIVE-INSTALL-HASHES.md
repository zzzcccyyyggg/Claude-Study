# Windows live installer evidence hashes

This manifest covers the original plaintext files reviewed for `docs/WINDOWS-LIVE-INSTALL-AUDIT.md`. Hashes are SHA-256 over the original bytes. The repository does not copy these executable files.

| Original relative path | Bytes | SHA-256 |
| --- | ---: | --- |
| `cedar/ops/BatchRight.ps1` | 1876 | `6a401a4e524fa4638aff73539c81c044a40dbaee1d1b612d290dd7ca2d3be818` |
| `cedar/ops/Common.ps1` | 3052 | `d94308828111f5f2d4734ec0350614d61b93bc9ca9ee8009207ee12d837aafe1` |
| `cedar/ops/Install.cmd` | 364 | `2a545073749cfbce64a7c308e1cbbff400ebbc45d0fb4a96ef03b14b48bd5136` |
| `cedar/ops/Install.ps1` | 10048 | `5c4e4b14f2bc26d57de88a04de9474c4873f14b90fb78a33c90b1fbf87644485` |
| `cedar/ops/Pause.cmd` | 188 | `b6fe7f0ccb5a805da45a72578d84c62eded57d7a127ad324ab96a878e76b0ac4` |
| `cedar/ops/Pause.ps1` | 74 | `7c85d0d54ea7bee3834c943644c69af38442200321b605856f292adb7f8b0a93` |
| `cedar/ops/Resume.cmd` | 190 | `72eece7fe998d50ba1fd1c64093b03547a132e5832add62a234f9c4701098150` |
| `cedar/ops/Resume.ps1` | 75 | `de566c01c63aa33631e3cecbf63b1c76f726334f55f378c03cbd96a785041d1c` |
| `cedar/ops/Rollback.cmd` | 365 | `723c716282f8954e60834bac21d49755c6e63b98c7057e81721bb65185d36795` |
| `cedar/ops/Rollback.ps1` | 1055 | `2807d6fec559ff5cfc6942656be02a3195f67df4110cd676b707343a387dd52d` |
| `cedar/ops/RunRelay.ps1` | 723 | `2f9ecb4f319ecde456fc4c69e341876a38573075f4d32e44d3b5f6ebbb7edd92` |
| `cedar/ops/RunStation.ps1` | 817 | `dd13c8b49f747685ca538f13d0e66be8c9054552ad132292fdbdeb9947dcef10` |
| `cedar/ops/Start.cmd` | 362 | `2ba2bf8cc7d4d7915a7d27cd710520505d68557bf06c5e8396e2a805badf1a07` |
| `cedar/ops/Start.ps1` | 1572 | `1ca11a821c301754d35c50cf976493f11e21b968d471e1ffc2df393dfdcf631f` |
| `cedar/ops/Stop.cmd` | 361 | `4b86b47aafdb59a68fc9ad3189d746d8b8ab71c330e91728170c57270f1a94d0` |
| `cedar/ops/Stop.ps1` | 469 | `afc8a126887449d1ab955f7e39a7dc95318d03485ce080e04f05c1bbc61a8f87` |
| `control-center/app.js` | 16219 | `a7118ddd9c640b2bc6698797066c436dc1060ce28488c253d7ed35dd0e801e38` |
| `control-center/center.py` | 6507 | `9f5417f6d7952e9f7622bb97af11c0394ba7db84223065dda900c83c503d88cb` |
| `control-center/index.html` | 1011 | `339eb3213c2a3a8c73bec5e99e3fcd89e02a13698f3e8b482329016e0696ccf7` |
| `control-center/probe.py` | 4594 | `c22c0d75eb3e52dd31215f35dc5f1fe3ab6410acbd3f9dc05093f9b6b4d44676` |
| `control-center/style.css` | 6344 | `daa70f92e1e7215eecf8a62ffaf50852508653a8e6dabd7d5279bd419e738b5a` |
| `control-center/test_center.py` | 1640 | `735e3ddbd40a73752e36e69e53ff38bef4b86f32e48e0ff696c0ac599240f9fa` |
| `control-center/启动控制中心.cmd` | 77 | `f9b15f0c7993f5f843269e42d031ebfa68406b078fd0fa3478c72f04f598ad38` |

Files covered: 23.

The source tree is local evidence under `outputs/EnvBuilder-算力站研究/netns-egress-infra/windows-client`; it is not fetched during build and is not part of the default Windows package.
