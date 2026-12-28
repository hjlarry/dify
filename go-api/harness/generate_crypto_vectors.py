#!/usr/bin/env python3
"""Generate real Python Dify 1.21.1 cryptographic test vectors for Go parity tests.

Uses the exact algorithms from api/libs/rsa.py, api/libs/password.py, and api/libs/passport.py.
Run via: uv run --project ../api python harness/generate_crypto_vectors.py
"""

from __future__ import annotations

import base64
import binascii
import hashlib
import hmac
import json
import os
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
REPO_ROOT = ROOT.parent
sys.path.insert(0, str(REPO_ROOT / "api"))

import jwt
from Crypto.Cipher import AES
from Crypto.PublicKey import RSA
from Crypto.Random import get_random_bytes
from libs import gmpy2_pkcs10aep_cipher

PREFIX_HYBRID = b"HYBRID:"


def py_encrypt_hybrid(text: str, pub_pem: bytes) -> str:
    aes_key = get_random_bytes(16)
    cipher_aes = AES.new(aes_key, AES.MODE_EAX)
    ciphertext, tag = cipher_aes.encrypt_and_digest(text.encode("utf-8"))
    rsa_key = RSA.import_key(pub_pem)
    cipher_rsa = gmpy2_pkcs10aep_cipher.new(rsa_key)
    enc_aes_key = cipher_rsa.encrypt(aes_key)
    raw = PREFIX_HYBRID + enc_aes_key + cipher_aes.nonce + tag + ciphertext
    return base64.b64encode(raw).decode("ascii")


def py_encrypt_legacy_rsa(text: str, pub_pem: bytes) -> str:
    rsa_key = RSA.import_key(pub_pem)
    cipher_rsa = gmpy2_pkcs10aep_cipher.new(rsa_key)
    raw = cipher_rsa.encrypt(text.encode("utf-8"))
    return base64.b64encode(raw).decode("ascii")


def py_hash_password(password: str, salt: bytes, pepper: str) -> str:
    dk = hashlib.pbkdf2_hmac("sha256", password.encode("utf-8"), salt, 10000)
    if pepper:
        dk = hmac.new(pepper.encode("utf-8"), dk, hashlib.sha256).digest()
    return base64.b64encode(binascii.hexlify(dk)).decode("ascii")


def main() -> None:
    rsa_key = RSA.generate(2048)
    priv_pem = rsa_key.export_key()
    pub_pem = rsa_key.publickey().export_key()

    plaintexts = [
        "sk-proj-test-openai-key-1234567890",
        '{"api_key":"sk-ant-测试中文🔑","endpoint":"https://api.example.com/v1"}',
        "",
        "A" * 4096,
    ]
    hybrid_cases = [{"plaintext": pt, "ciphertext_b64": py_encrypt_hybrid(pt, pub_pem)} for pt in plaintexts]
    legacy_case = {
        "plaintext": "sk-legacy-short-token",
        "ciphertext_b64": py_encrypt_legacy_rsa("sk-legacy-short-token", pub_pem),
    }

    salt = os.urandom(16)
    salt_b64 = base64.b64encode(salt).decode("ascii")
    password_cases = [
        {
            "password": "DifyPassword2026!",
            "salt_b64": salt_b64,
            "pepper": "",
            "hash_b64": py_hash_password("DifyPassword2026!", salt, ""),
        },
        {
            "password": "DifyPassword2026!",
            "salt_b64": salt_b64,
            "pepper": "prod-pepper-secret-xyz",
            "hash_b64": py_hash_password("DifyPassword2026!", salt, "prod-pepper-secret-xyz"),
        },
    ]

    secret_key = "dify-test-secret-key-for-hs256-parity"
    jwt_valid = jwt.encode(
        {
            "user_id": "11111111-2222-3333-4444-555555555555",
            "sub": "Console API Passport",
            "exp": 1893456000,
        },
        secret_key,
        algorithm="HS256",
    )
    jwt_expired = jwt.encode(
        {
            "user_id": "11111111-2222-3333-4444-555555555555",
            "sub": "Console API Passport",
            "exp": 1700000000,
        },
        secret_key,
        algorithm="HS256",
    )

    out = {
        "generated_by": "api/libs/rsa.py + password.py + passport.py",
        "rsa_public_pem": pub_pem.decode("ascii"),
        "rsa_private_pem": priv_pem.decode("ascii"),
        "hybrid_cases": hybrid_cases,
        "legacy_rsa_case": legacy_case,
        "password_cases": password_cases,
        "jwt_secret_key": secret_key,
        "jwt_valid": jwt_valid,
        "jwt_expired": jwt_expired,
    }

    out_path = ROOT / "golden" / "fixtures" / "crypto_vectors.json"
    out_path.parent.mkdir(parents=True, exist_ok=True)
    out_path.write_text(json.dumps(out, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(f"Wrote Python->Go crypto parity vectors to {out_path}")


if __name__ == "__main__":
    main()
