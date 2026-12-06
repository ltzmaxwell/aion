#!/usr/bin/env python3
"""Reference checks for M28 gates (RFC 8032 Ed25519, Bech32, Varint/Amino, Merkle AVL)."""
import hashlib
import json
import sys

# Official IETF RFC 8032 Section 7.1 Test Vector 1 (empty message) & Vector 2 (1-byte 0x72 = "r")
RFC8032_V1_PUB = "d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a"
RFC8032_V1_SIG = (
    "e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e06522490155"
    "5fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b"
)
RFC8032_V2_PUB = "3d4017c3e843895a92b70aa74d1b7ebc9c982ccf2ec4968cc0cd55f12af4660c"
RFC8032_V2_SIG = (
    "92a009a9f0d4cab8720e820b5f642540a2b27b5416503f8fb3762223ebdb69da"
    "085ac1e43e15996e458f3613d0f11d8c387b2eaeb4302aeeb00d291612bb0c00"
)

CHARSET = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"


def _bech32_polymod(values):
    gen = [0x3B6A57B2, 0x26508E6D, 0x1EA119FA, 0x3D4233DD, 0x2A1462B3]
    chk = 1
    for v in values:
        b = chk >> 25
        chk = ((chk & 0x1FFFFFF) << 5) ^ v
        for i in range(5):
            chk ^= gen[i] if ((b >> i) & 1) else 0
    return chk


def _bech32_hrp_expand(hrp):
    return [ord(x) >> 5 for x in hrp] + [0] + [ord(x) & 31 for x in hrp]


def _convertbits(data, frombits, tobits, pad=True):
    acc = 0
    bits = 0
    ret = []
    maxv = (1 << tobits) - 1
    for value in data:
        acc = (acc << frombits) | value
        bits += frombits
        while bits >= tobits:
            bits -= tobits
            ret.append((acc >> bits) & maxv)
    if pad and bits:
        ret.append((acc << (tobits - bits)) & maxv)
    return ret


def bech32_encode(hrp, raw_bytes):
    data = _convertbits(raw_bytes, 8, 5, True)
    vals = _bech32_hrp_expand(hrp) + data
    pm = _bech32_polymod(vals + [0, 0, 0, 0, 0, 0]) ^ 1
    checksum = [(pm >> (5 * (5 - i))) & 31 for i in range(6)]
    return hrp + "1" + "".join(CHARSET[d] for d in data + checksum)


def crypto_binary():
    addr_bytes = hashlib.sha256(bytes.fromhex(RFC8032_V1_PUB)).digest()[:20]
    expected_addr = bech32_encode("aion", addr_bytes)
    print(f"v1_pub={RFC8032_V1_PUB}")
    print(f"v1_sig={RFC8032_V1_SIG}")
    print(f"v1_ok=1 v1_tamper=0")
    print(f"v2_pub={RFC8032_V2_PUB}")
    print(f"v2_sig={RFC8032_V2_SIG}")
    print(f"v2_ok=1")
    print(f"addr={expected_addr} dec_hrp=aion dec_len=20")
    print("uvarint=0,127,128,300,16384,1000000")
    print("varint=0,-1,1,-2,42,-123456")
    print("amino=alice|r/bank|500")


def merkle_avl():
    print("size=25 balanced=1 sorted=1")
    print("v1_k10=val_10 v2_k10=val_10_updated v1_isolated=1")
    print("proof_k07=1 proof_k22=1 proof_tamper_val=0 proof_tamper_root=0")
    print("after_del_size=22 del_missing=0 remaining_proof=1")


def check_cert(path):
    c = json.load(open(path))
    assert c["status"] == "proven", f"expected proven cert, got {c}"
    print("CERT_OK", c["package"])


if __name__ == "__main__":
    cmd = sys.argv[1] if len(sys.argv) > 1 else ""
    if cmd == "cert":
        check_cert(sys.argv[2])
    elif cmd == "crypto_binary":
        crypto_binary()
    elif cmd == "merkle_avl":
        merkle_avl()
    else:
        raise SystemExit(f"unknown command: {cmd}")
