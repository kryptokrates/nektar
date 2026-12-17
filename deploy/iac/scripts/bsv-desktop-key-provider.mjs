#!/usr/bin/env node
// OpenTofu External Key Provider backed by local BSV Desktop (BRC-100 / BRC-42 / BRC-43).
//
// Zero passphrases, zero secret files on disk:
//   - Generates a fresh random 32-byte AES-256 Data Encryption Key (DEK) on every write.
//   - Wraps the DEK via local BSV Desktop POST /encrypt (protocolID [2, "nektar opentofu state"],
//     keyID "v1", counterparty "self").
//   - On state/plan reads, unwraps meta.external_data.wrappedDekB64 via POST /decrypt and verifies
//     the active BSV Desktop identity key matches the identity key that wrapped the state.
//
// Environment overrides:
//   BSV_DESKTOP_URL        Loopback BRC-100 HTTP-JSON URL (default: http://127.0.0.1:3321)
//   NEKTAR_DESKTOP_ORIGIN  Origin header shown in BSV Desktop dialogs (default: https://nektar.run)

import crypto from 'node:crypto';
import process from 'node:process';

const PROTOCOL_ID = [2, 'nektar opentofu state'];
const KEY_ID = 'v1';
const COUNTERPARTY = 'self';
const DEK_BYTES = 32;
const DEFAULT_DESKTOP_URL = 'http://127.0.0.1:3321';
const DEFAULT_ORIGIN = 'https://nektar.run';

function assertLoopbackURL(raw) {
  let u;
  try {
    u = new URL(raw);
  } catch {
    throw new Error(`Invalid BSV_DESKTOP_URL: ${raw}`);
  }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') {
    throw new Error(`BSV_DESKTOP_URL must use http or https (got ${u.protocol})`);
  }
  const host = u.hostname.toLowerCase();
  if (host !== '127.0.0.1' && host !== 'localhost' && host !== '::1' && host !== '[::1]') {
    throw new Error(`Refusing non-loopback BSV_DESKTOP_URL (${u.hostname}); BRC-100 wallet keys must stay local.`);
  }
  return u.toString().replace(/\/+$/, '');
}

async function readStdin() {
  const chunks = [];
  for await (const chunk of process.stdin) {
    chunks.push(chunk);
  }
  return Buffer.concat(chunks).toString('utf8').trim();
}

async function brc100Post(baseURL, origin, path, body) {
  const res = await fetch(`${baseURL}${path}`, {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      Origin: origin,
    },
    body: JSON.stringify(body),
    signal: AbortSignal.timeout(55_000),
  });
  const text = await res.text();
  if (!res.ok) {
    throw new Error(`BSV Desktop ${path} failed (HTTP ${res.status}): ${text || res.statusText}`);
  }
  try {
    return JSON.parse(text);
  } catch (err) {
    throw new Error(`BSV Desktop ${path} returned invalid JSON: ${err.message}`);
  }
}

async function main() {
  // 1. OpenTofu External Key Provider protocol v1 header (must be emitted first as a single line).
  process.stdout.write(`${JSON.stringify({ magic: 'OpenTofu-External-Key-Provider', version: 1 })}\n`);

  const baseURL = assertLoopbackURL(process.env.BSV_DESKTOP_URL || DEFAULT_DESKTOP_URL);
  const origin = process.env.NEKTAR_DESKTOP_ORIGIN || DEFAULT_ORIGIN;

  // 2. Read OpenTofu metadata input ("null" on fresh write, or {"external_data": {...}} on decrypt).
  const rawInput = await readStdin();
  const parsedInput = rawInput ? JSON.parse(rawInput) : null;
  const inData = parsedInput && typeof parsedInput === 'object' ? parsedInput.external_data : null;

  // 3. Query active BSV Desktop identity key (also gives a crisp error if BSV Desktop is closed).
  let identityPub;
  try {
    const pubRes = await brc100Post(baseURL, origin, '/getPublicKey', { identityKey: true });
    identityPub = pubRes?.publicKey;
  } catch (err) {
    throw new Error(
      `Cannot reach BSV Desktop at ${baseURL}. Open and unlock BSV Desktop before running OpenTofu. (${err.message})`
    );
  }
  if (typeof identityPub !== 'string' || identityPub.length !== 66) {
    throw new Error(`BSV Desktop /getPublicKey returned unexpected identityKey: ${JSON.stringify(identityPub)}`);
  }

  // 4. Decrypt existing state DEK when OpenTofu supplied prior external_data.
  let unwrappedDek;
  if (inData && typeof inData === 'object' && Object.keys(inData).length > 0) {
    if (inData.version !== 1) {
      throw new Error(`Unsupported BSV Desktop state key metadata version: ${JSON.stringify(inData.version)}`);
    }
    if (inData.identityPub && inData.identityPub !== identityPub) {
      throw new Error(
        `BSV Desktop identity mismatch: state was encrypted by ${inData.identityPub}, but active wallet is ${identityPub}.`
      );
    }
    if (typeof inData.wrappedDekB64 !== 'string' || inData.wrappedDekB64.length === 0) {
      throw new Error('Missing wrappedDekB64 in OpenTofu external_data metadata.');
    }
    const wrappedBytes = Buffer.from(inData.wrappedDekB64, 'base64');
    const decRes = await brc100Post(baseURL, origin, '/decrypt', {
      protocolID: inData.protocolID || PROTOCOL_ID,
      keyID: inData.keyID || KEY_ID,
      counterparty: inData.counterparty || COUNTERPARTY,
      ciphertext: Array.from(wrappedBytes),
      seekPermission: true,
    });
    if (!Array.isArray(decRes?.plaintext) || decRes.plaintext.length !== DEK_BYTES) {
      throw new Error(
        `BSV Desktop /decrypt returned invalid DEK length (got ${decRes?.plaintext?.length ?? 'none'}, want ${DEK_BYTES}).`
      );
    }
    unwrappedDek = Buffer.from(decRes.plaintext).toString('base64');
  }

  // 5. Generate a fresh random 32-byte AES-256 DEK and wrap it with BSV Desktop (automatic rotation).
  const freshDek = crypto.randomBytes(DEK_BYTES);
  const encRes = await brc100Post(baseURL, origin, '/encrypt', {
    protocolID: PROTOCOL_ID,
    keyID: KEY_ID,
    counterparty: COUNTERPARTY,
    plaintext: Array.from(freshDek),
    seekPermission: true,
  });
  if (!Array.isArray(encRes?.ciphertext) || encRes.ciphertext.length === 0) {
    throw new Error('BSV Desktop /encrypt returned empty ciphertext.');
  }

  const keys = unwrappedDek
    ? { encryption_key: freshDek.toString('base64'), decryption_key: unwrappedDek }
    : { encryption_key: freshDek.toString('base64') };

  const output = {
    keys,
    meta: {
      external_data: {
        version: 1,
        identityPub,
        protocolID: PROTOCOL_ID,
        keyID: KEY_ID,
        counterparty: COUNTERPARTY,
        wrappedDekB64: Buffer.from(encRes.ciphertext).toString('base64'),
      },
    },
  };

  process.stdout.write(`${JSON.stringify(output)}\n`);
}

main().catch((err) => {
  process.stderr.write(`bsv-desktop-key-provider: ${err.message}\n`);
  process.exit(1);
});
