// Tests for the jobs' cron function: node --test deploy/helm/studio/files/
import assert from "node:assert/strict";
import { mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createServer } from "node:http";
import { createRequire } from "node:module";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, before, beforeEach, test } from "node:test";

const handler = createRequire(import.meta.url)("./jobs.js");

let root;
let server;
let calls;
let url;

before(async () => {
  server = createServer((req, res) => {
    calls.push({ method: req.method, url: req.url, auth: req.headers.authorization });
    res.writeHead(200, { "content-type": "application/json" }).end(JSON.stringify({ job: "x", done: 2 }));
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  url = `http://127.0.0.1:${server.address().port}`;
});

after(() => server.close());

beforeEach(() => {
  calls = [];
  root = mkdtempSync(join(tmpdir(), "studio-jobs-"));
  mkdirSync(join(root, "configs/rcs-studio/studio-jobs"), { recursive: true });
  mkdirSync(join(root, "secrets/rcs-studio/studio-jobs-token"), { recursive: true });
  writeFileSync(join(root, "configs/rcs-studio/studio-jobs/url"), url + "\n");
  writeFileSync(join(root, "secrets/rcs-studio/studio-jobs-token/STUDIO_JOBS_TOKEN"), "s3cret\n");
  process.env.STUDIO_JOBS_ROOT = root;
});

const ctx = (timer) => ({ request: { headers: timer ? { "x-fission-timer-name": timer } : {} } });

test("posts the timer's job with the mounted token", async () => {
  const r = await handler(ctx("studio-jobs-workspace-cleanup"));
  assert.equal(r.status, 200);
  assert.deepEqual(JSON.parse(r.body), { job: "x", done: 2 });
  assert.deepEqual(calls, [{ method: "POST", url: "/internal/jobs/workspace-cleanup", auth: "Bearer s3cret" }]);
  rmSync(root, { recursive: true });
});

// jobs.existingSecret may name any Secret: the function finds the token by its key.
test("a Secret with another name works", async () => {
  rmSync(join(root, "secrets"), { recursive: true });
  mkdirSync(join(root, "secrets/rcs-studio/my-jobs"), { recursive: true });
  writeFileSync(join(root, "secrets/rcs-studio/my-jobs/STUDIO_JOBS_TOKEN"), "other\n");
  const r = await handler(ctx("studio-jobs-access-sync"));
  assert.equal(r.status, 200);
  assert.deepEqual(calls, [{ method: "POST", url: "/internal/jobs/access-sync", auth: "Bearer other" }]);
});

test("an unknown timer name is a 400 without a call", async () => {
  for (const name of [undefined, "other-timer", "studio-jobs-../../x", "studio-jobs-drop-tables"]) {
    const r = await handler(ctx(name));
    assert.equal(r.status, 400, String(name));
  }
  assert.equal(calls.length, 0);
});

test("a missing token file is a 500 without a call", async () => {
  rmSync(join(root, "secrets"), { recursive: true });
  const r = await handler(ctx("studio-jobs-access-sync"));
  assert.equal(r.status, 500);
  assert.doesNotMatch(r.body, /s3cret/);
  assert.equal(calls.length, 0);
});

test("studio's answer status is passed on", async () => {
  server.removeAllListeners("request");
  server.on("request", (req, res) => {
    calls.push(req.url);
    res.writeHead(409).end('{"error":{"code":"JOB_RUNNING"}}');
  });
  const r = await handler(ctx("studio-jobs-publish-tracking"));
  assert.equal(r.status, 409);
  assert.deepEqual(calls, ["/internal/jobs/publish-tracking"]);
});
