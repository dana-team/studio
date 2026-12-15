"use strict";
// Test fixture: stands in for the bundle scripts/build-functions.mjs commits.
module.exports = { default: async () => ({ status: 200, body: "hello" }) };
module.exports = module.exports.default;
