// Package guestio is the transport between the host agent and the in-guest PID 1
// (flame-init): a tar stream on a raw block device, with a commit record in block 0
// (PLAN.md section 4.1).
//
// Layout: block 0 (BlockSize bytes) is the commit record; blocks 1.. hold one tar
// stream, zero-padded to a whole block. An all-zero block 0 means "never committed".
//
// Writers commit last: payload, Sync, then block 0, Sync. Readers trust nothing before
// they verify: the record must parse and carry the expected attempt ID, its declared
// length must fit the device, the whole payload must hash to the declared digest, and
// the tar stream must parse to exactly the declared entry count within Limits. Only then
// is a payload returned (ReadDrive) or anything written to disk (ExtractTar).
//
// Tar rules, on every read and write path: regular files and directories only; names
// are relative, clean, slash-separated, free of NUL and of empty, "." and ".."
// components; no duplicates (a file and a directory of the same name are duplicates);
// no entry beneath a file; limits on entry count, path length and total file bytes;
// modes keep only the permission bits 0o777.
//
// This package imports the standard library only: it is linked into flame-init.
package guestio
