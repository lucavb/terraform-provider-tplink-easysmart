# Config backup test fixtures

Binary captures used by `cfg_test.go`. VLAN display names are fictional lab labels;
the obfuscated credential block at `0x38` is zeroed so no device secrets are stored.

When adding a fixture from a real switch, rename VLAN strings and scrub `0x38-0x59`
before committing.
