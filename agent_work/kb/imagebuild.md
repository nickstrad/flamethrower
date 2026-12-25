# `flame image build` (internal/imagebuild): how it works and what bit

Added by Opus 5.5, chunk n4, 2026-12-25. Evidence: the tests in `internal/imagebuild`,
`scripts/demo-image.sh`, and the commands named below. The contract (what the guest
needs) is `docs/knowledge/guest-contract.md`; this is how the build meets it.

- **Shape.** `Stage` (input kinds) → `Stager` (rules, into a scratch tree) → inject
  flame-init and the mount points → `Measure`/`SizeFor` → `Mkfs` (`mkfs.ext4 -d`) →
  `FixOwnership` (`debugfs -w -f`) → `VerifyImage` (`debugfs stat`/`dump`) → only then the
  output directory is created. Any error before that leaves nothing in `--out`; the
  scratch tree is removed on every path (tests check both).
- **Confinement is two layers.** Every staging write goes through an `os.Root` (Go 1.24+;
  Symlink, Link, RemoveAll on Root since 1.25), so the kernel refuses a path that leaves
  the tree even if the rules were wrong. The rules themselves refuse a write through any
  link in the staged tree (`checkParents`), which is stricter than `os.Root` (it follows
  links that stay inside). Mutation check: deleting the "through a link" branch is still
  caught by the "not a directory" branch beside it (a link's Lstat is not a directory);
  the separate branch is kept for its message.
- **Links.** A symlink's target is checked lexically from the link's directory: an
  absolute target is read from the image root (as the guest reads it) and is accepted; a
  relative one that climbs above the root is refused. `x/../../../y` from `a/b/c` is
  *inside* (depth 2 +1 −3 = 0); one more `..` is out. Hard links must name a regular file
  already staged.
- **Ownership without root.** Nothing is chowned in the scratch tree; `mkfs.ext4 -d`
  copies the builder's own uid and the staged modes, then `debugfs` `sif PATH uid|gid|mode`
  rewrites every inode whose staged lstat differs from what the archive asked for. On
  vm-1 (root) an Alpine tree needs ~9 such inodes (`/etc/shadow` 0640 group shadow, …);
  as a normal user, all of them. debugfs quoting: `"..."` with `""` for a quote (a name
  with a space and a quote is in `TestOwnersAndModesReachTheImage`).
- **debugfs exits 0 on errors.** It prints them on stderr and carries on; the only
  normal stderr line is its version banner. `debugfsErrors` treats any other stderr line
  as a failure.
- **mke2fs drops a short last group** (`ext2fs_initialize`): a last block group shorter
  than its overhead (3 + its inode-table blocks + a superblock/descriptor copy) plus 50
  blocks is cut off, and a one-group filesystem that short is refused ("Not enough space
  to build proposed filesystem while setting up superblock"). The sizing property found
  this at once when held to the estimate with no slack and no MiB rounding; `sizeBlocks`
  now pads the last group. With MiB rounding and 8 MiB slack the property never saw it:
  test the estimate, not the padded answer.
- **Filesystem features.** `-b 4096 -I 256 -N <counted> -m 0 -O ^has_journal,^resize_inode
  -E root_owner=0:0`. No journal and no resize inode: the rootfs is attached read-only,
  and both would add size the estimate has to guess (the journal's size depends on the
  filesystem's). Booted fine on the 6.1.155 guest kernel (`demo-image`, run-local).
- **`docker save` on vm-1 (Docker 29, containerd store)** writes an OCI layout *and* a
  `manifest.json`; its layers are the registry's gzip blobs (curlimages/curl: one 10 MB
  layer), and `index.json` points at a manifest list. `Stage` prefers `manifest.json`
  when present; layer digests are checked when the path is `blobs/sha256/<hex>`.
  zstd layers are refused with a message. `docker export` of a container that was only
  `docker create`d holds no device nodes (curlimages/curl: none).
- **Reading members of a tar by offset.** `archive/tar` has read exactly the header
  blocks when `Next` returns, so a counting reader gives each member's data offset and an
  `io.SectionReader` reads layers in manifest order without unpacking the archive. A
  gzipped image archive is decompressed into the scratch directory first.
- **Defaults outside the checkout.** `--pins images/pins.env` is relative to the current
  directory; the build also tries `../images/pins.env` beside the `flame` binary, found
  when the worked example was first run from `/tmp` (it failed). `run-local` and
  `--verify` read `images/pins.env` the same cwd-relative way and fall back to
  `/opt/lab-firecracker`.
- **Cost.** curlimages/curl (24 MB of files, 627 entries) builds to a 39 MiB image in a
  few seconds; each image directory also copies the 44 MB kernel. The sizing property
  runs real mkfs per case (~0.2 s each, ~20 s per 100 cases).
