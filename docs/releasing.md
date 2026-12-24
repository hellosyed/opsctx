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

   A workflow in the tap then installs it on macOS and Linux.

   This step is by hand on purpose. The workflow's own token only works for this repository, and pushing to the tap would need another one that has to be stored and renewed.

## Trying it out

To try a release without publishing, run `goreleaser release --snapshot --clean`. CI does that for every change, and installs the cask with Homebrew on macOS and Linux.
