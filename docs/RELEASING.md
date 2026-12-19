# Releasing

A pushed tag `v<version>` runs [release.yml](../.github/workflows/release.yml): the binaries, the machine image and the
GitHub Release `v<version>`, which also carries the npm package CI built, `lunafold-<version>.tgz`. The package holds
README.md and LICENSE as they are at the tag, and npm shows that README until the next version. The npm publish job
runs only when the repository variable `NPM_TRUSTED_PUBLISHING` is `true`. npm sets up trusted publishing only for a
package that exists, so the first version is published by hand.

## First release: 0.1.3

v0.1.0, v0.1.1 and v0.1.2 were tagged and have GitHub Releases, but none was published to npm: each failed its test
with real accounts (step 7). 0.1.3 is the first version there.

1. README.md's setup command names the version to tag (`npx lunafold@0.1.3 init`). The pre-release text in README.md,
   docs/guide/setup.md and docs/guide/development.md is already replaced.
2. CI is green on the commit to tag, and its message has no `[skip ci]` (release.yml would not start).
3. Tag it and push the tag: `git tag v0.1.3 <commit>`, then `git push origin v0.1.3`.
4. Wait for the release run (Actions → release) to finish, then go on to step 8 without a break: until the publish,
   anyone could take the npm name `lunafold`, and the release's `lunafold setup` runs `npx lunafold@0.1.3 init`. The
   run's npm publish job is skipped; its summary repeats steps 5 to 8, with the file's SHA-256.
5. Download the package CI built: `gh release download v0.1.3 -R hazemdawahi/lunafold -p lunafold-0.1.3.tgz`. Check
   that it is the file the run built (a release asset can be replaced): the summary's
   `echo '<sha256>  lunafold-0.1.3.tgz' | shasum -a 256 -c` prints `lunafold-0.1.3.tgz: OK`.
6. Make the machine image public (Fly cannot pull a private one; this cannot be undone): on GitHub, your package
   `lunafold-machine` → Package settings → Danger Zone → Change visibility → Public. Done for v0.1.0; it stays public.
7. Test that file with your real accounts, as a published version can never be published again: in that folder,
   `npx --yes --package ./lunafold-0.1.3.tgz -- lunafold init`, then use Lunafold from the phone with the real Claude
   Code. If something fails, don't publish: delete the release and its tag
   (`gh release delete v0.1.3 -R hazemdawahi/lunafold --cleanup-tag --yes`, then `git tag -d v0.1.3`), fix it and
   release the fix as the next version: start again at step 1 with 0.1.4 in place of 0.1.3. Never tag v0.1.3 again:
   for a version it already installed, `init` keeps the laptop binary (and the router, if its configuration is
   unchanged), so a retest would not run the fix.
8. In that folder, signed in to npm (`npm login`; `npm whoami` shows your user), in an interactive terminal:
   `npm publish ./lunafold-0.1.3.tgz --access public --tag latest`. For 2FA, npm prints "Authenticate your account
   at:" and a URL: press Enter, then approve with your security key in the browser (npm 10.9.4 and later do this). If
   npm answers that you may not publish `lunafold` (someone else took the name), delete the release and its tag as in
   step 7.
9. Wait for npm's malware scan (about 5 minutes, sometimes 15 or more). Until it ends, the version cannot be installed.
10. Check: `npx lunafold@0.1.3 --version` prints `0.1.3`.

## Before the next release

1. On npmjs.com, package `lunafold` → Settings → Trusted publishing → GitHub Actions: Organization or user
   `hazemdawahi`, Repository `lunafold`, Workflow filename `release.yml`, Environment name `npm`, and under allowed
   actions tick `npm publish`. A setting expires when no publish succeeds with it within 2 days.
2. Set the repository variable: `gh variable set NPM_TRUSTED_PUBLISHING --body true -R hazemdawahi/lunafold`.
3. Within those 2 days, put the new version in README.md's setup command and tag it as in steps 2 and 3 above. Its release run's npm publish job publishes the
   package, with provenance; nothing is published by hand.
4. After that publish, on npmjs.com, package `lunafold` → Settings → Publishing access → "Require two-factor
   authentication and disallow tokens" → Update Package Settings.
