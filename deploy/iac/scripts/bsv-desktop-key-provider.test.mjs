import assert from 'node:assert/strict';
import crypto from 'node:crypto';
import http from 'node:http';
import path from 'node:path';
import { execFile } from 'node:child_process';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const SCRIPT = path.join(__dirname, 'bsv-desktop-key-provider.mjs');

function runProvider(stdinPayload, envOverrides = {}) {
  return new Promise((resolve) => {
    const child = execFile(
      process.execPath,
      [SCRIPT],
      { env: { ...process.env, ...envOverrides } },
      (err, stdout, stderr) => {
        resolve({ code: err ? err.code ?? 1 : 0, stdout, stderr });
      }
    );
    child.stdin.end(stdinPayload);
  });
}

function startMockDesktop(identityPub) {
  const masterKey = crypto.createHash('sha256').update(identityPub).digest();
  const seenOrigins = [];
  const server = http.createServer((req, res) => {
    seenOrigins.push(req.headers.origin || '');
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => {
      const body = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}');
      res.setHeader('Content-Type', 'application/json');
      if (req.url === '/getPublicKey' && body.identityKey === true) {
        res.end(JSON.stringify({ publicKey: identityPub }));
        return;
      }
      if (req.url === '/encrypt') {
        const iv = crypto.randomBytes(12);
        const cipher = crypto.createCipheriv('aes-256-gcm', masterKey, iv);
        const ct = Buffer.concat([cipher.update(Buffer.from(body.plaintext)), cipher.final()]);
        const tag = cipher.getAuthTag();
        const blob = Buffer.concat([iv, tag, ct]);
        res.end(JSON.stringify({ ciphertext: Array.from(blob) }));
        return;
      }
      if (req.url === '/decrypt') {
        const blob = Buffer.from(body.ciphertext);
        const iv = blob.subarray(0, 12);
        const tag = blob.subarray(12, 28);
        const ct = blob.subarray(28);
        const decipher = crypto.createDecipheriv('aes-256-gcm', masterKey, iv);
        decipher.setAuthTag(tag);
        const pt = Buffer.concat([decipher.update(ct), decipher.final()]);
        res.end(JSON.stringify({ plaintext: Array.from(pt) }));
        return;
      }
      res.statusCode = 404;
      res.end(JSON.stringify({ error: 'not found' }));
    });
  });
  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve({
        url: `http://127.0.0.1:${addr.port}`,
        seenOrigins,
        close: () => new Promise((r) => server.close(r)),
      });
    });
  });
}

test('BSV Desktop external key provider encrypts, rotates, and decrypts via BRC-100', async () => {
  const pub = '02' + 'a'.repeat(64);
  const mock = await startMockDesktop(pub);
  try {
    // 1. Fresh state write (stdin = "null")
    const r1 = await runProvider('null', { BSV_DESKTOP_URL: mock.url });
    assert.equal(r1.code, 0, r1.stderr);
    const [hdr1, body1] = r1.stdout.trim().split('\n');
    assert.deepEqual(JSON.parse(hdr1), { magic: 'OpenTofu-External-Key-Provider', version: 1 });
    const out1 = JSON.parse(body1);
    assert.equal(Buffer.from(out1.keys.encryption_key, 'base64').length, 32);
    assert.equal(out1.keys.decryption_key, undefined);
    assert.equal(out1.meta.external_data.identityPub, pub);
    assert.deepEqual(out1.meta.external_data.protocolID, [2, 'nektar opentofu state']);
    assert.ok(mock.seenOrigins.every((o) => o === 'https://nektar.run'));

    // 2. Subsequent read + key rotation (stdin = meta from run 1)
    const r2 = await runProvider(JSON.stringify(out1.meta), { BSV_DESKTOP_URL: mock.url });
    assert.equal(r2.code, 0, r2.stderr);
    const [, body2] = r2.stdout.trim().split('\n');
    const out2 = JSON.parse(body2);
    assert.equal(out2.keys.decryption_key, out1.keys.encryption_key);
    assert.notEqual(out2.keys.encryption_key, out1.keys.encryption_key);
    assert.equal(Buffer.from(out2.keys.encryption_key, 'base64').length, 32);
  } finally {
    await mock.close();
  }
});

test('fails closed on mismatched BSV Desktop identity key', async () => {
  const mockA = await startMockDesktop('02' + 'a'.repeat(64));
  const mockB = await startMockDesktop('03' + 'b'.repeat(64));
  try {
    const r1 = await runProvider('null', { BSV_DESKTOP_URL: mockA.url });
    assert.equal(r1.code, 0);
    const out1 = JSON.parse(r1.stdout.trim().split('\n')[1]);

    const r2 = await runProvider(JSON.stringify(out1.meta), { BSV_DESKTOP_URL: mockB.url });
    assert.notEqual(r2.code, 0);
    assert.match(r2.stderr, /identity mismatch/i);
  } finally {
    await mockA.close();
    await mockB.close();
  }
});

test('fails closed on non-loopback BSV_DESKTOP_URL', async () => {
  const r = await runProvider('null', { BSV_DESKTOP_URL: 'https://evil.example.com:3321' });
  assert.notEqual(r.code, 0);
  assert.match(r.stderr, /non-loopback/i);
});
