# Releasing

1. Move the changes in `CHANGELOG.md` under a new version, and commit.
2. Tag and push:

   ```bash
   git tag v0.1.0
   git push origin v0.1.0
   ```

3. The release workflow builds the archives, the checksums and the Homebrew cask, and makes a **draft** release. Check it, add the changes from the changelog, and publish it.
4. Update the tap. The cask has the checksums of this release and is attached to it as `opsctx.rb`:

   ```bash
   git clone git@github.com:hellosyed/homebrew-tap.git && cd homebrew-tap
   mkdir -p Casks
   gh release download v0.1.0 --repo hellosyed/opsctx --pattern opsctx.rb --dir Casks --clobber
   git add Casks/opsctx.rb && git commit -m "opsctx 0.1.0" && git push
   ```

   This step is by hand on purpose. The workflow's own token only works for this repository, and pushing to the tap would need another one that has to be stored and renewed.

## The first release

The steps above need a public repository, because Homebrew downloads the archives without a login. Before the first release:

1. Make this repository public.
2. Create the public repository `hellosyed/homebrew-tap`, with a short README.

After it, check `brew install --cask hellosyed/tap/opsctx` on a Mac, and add that command and the prebuilt archives to "Install" in the README.

## Trying it out

To try a release without publishing, run `goreleaser release --snapshot --clean`. CI does that for every change, and installs the cask with Homebrew on macOS and Linux.
