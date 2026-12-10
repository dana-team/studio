// Studio's background jobs scheduler: a Fission Node (v2 handler) function
// run by three TimeTriggers named studio-jobs-<job>. It calls studio's
// POST /internal/jobs/<job> with the shared STUDIO_JOBS_TOKEN and passes on
// studio's answer. No packages: Node >= 20's fetch.
//
// Fission mounts the function's ConfigMap and Secret at
// /configs/<namespace>/<name>/<key> and /secrets/<namespace>/<name>/<key>.
"use strict";

const fs = require("node:fs");
const path = require("node:path");

const PREFIX = "studio-jobs-";
const JOBS = new Set(["workspace-cleanup", "access-sync", "publish-tracking"]);

// Finds <root>/<kind>/<any namespace>/<name>/<key>.
function mounted(kind, name, key) {
  const root = process.env.STUDIO_JOBS_ROOT || "/";
  const base = path.join(root, kind);
  let namespaces = [];
  try {
    namespaces = fs.readdirSync(base);
  } catch {
    // not mounted
  }
  for (const ns of namespaces) {
    try {
      return fs.readFileSync(path.join(base, ns, name, key), "utf8").trim();
    } catch {
      // not in this namespace
    }
  }
  return "";
}

module.exports = async function (context) {
  const headers = (context.request && context.request.headers) || {};
  const timer = String(headers["x-fission-timer-name"] || "");
  const job = timer.startsWith(PREFIX) ? timer.slice(PREFIX.length) : "";
  if (!JOBS.has(job)) {
    return { status: 400, body: JSON.stringify({ error: `not a studio job timer: ${timer || "(none)"}` }) };
  }
  const url = mounted("configs", "studio-jobs", "url");
  const token = mounted("secrets", "studio-jobs-token", "STUDIO_JOBS_TOKEN");
  if (!url || !token) {
    return { status: 500, body: JSON.stringify({ error: "ConfigMap studio-jobs (url) or Secret studio-jobs-token (STUDIO_JOBS_TOKEN) is not mounted" }) };
  }
  try {
    const res = await fetch(`${url.replace(/\/+$/, "")}/internal/jobs/${job}`, {
      method: "POST",
      headers: { authorization: `Bearer ${token}` },
      signal: AbortSignal.timeout(5 * 60 * 1000),
    });
    const body = await res.text();
    console.log(`studio job ${job}: ${res.status} ${body.slice(0, 500)}`);
    return { status: res.status, headers: { "content-type": "application/json" }, body };
  } catch (err) {
    console.error(`studio job ${job}: ${err && err.message}`);
    return { status: 502, body: JSON.stringify({ error: `calling studio: ${err && err.message}` }) };
  }
};
