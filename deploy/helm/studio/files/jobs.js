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

function list(dir) {
  try {
    return fs.readdirSync(dir);
  } catch {
    return []; // not mounted
  }
}

// Finds <root>/<kind>/<any namespace>/<name>/<key>; with no name, the first
// mount of that kind holding key (the jobs Secret's name is a chart value).
function mounted(kind, name, key) {
  const base = path.join(process.env.STUDIO_JOBS_ROOT || "/", kind);
  for (const ns of list(base)) {
    for (const n of name ? [name] : list(path.join(base, ns))) {
      try {
        return fs.readFileSync(path.join(base, ns, n, key), "utf8").trim();
      } catch {
        // not here
      }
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
  const token = mounted("secrets", "", "STUDIO_JOBS_TOKEN");
  if (!url || !token) {
    return { status: 500, body: JSON.stringify({ error: "ConfigMap studio-jobs (url) or the jobs Secret (key STUDIO_JOBS_TOKEN) is not mounted" }) };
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
