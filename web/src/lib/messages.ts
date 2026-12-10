// Plain messages for studio's error codes. Unknown codes show the server's
// message, which is written for users too.
import { ApiError } from "../api/client";

function time(iso: unknown): string {
  const d = new Date(typeof iso === "string" ? iso : NaN);
  return Number.isNaN(d.getTime()) ? "later" : d.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
}

export function explain(e: unknown): string {
  if (!(e instanceof ApiError)) return "Studio did not answer; try again.";
  switch (e.code) {
    case "EDIT_FORBIDDEN":
      return "You can read this namespace but not change it. Ask for edit rights to create or change apps here.";
    case "NAME_TAKEN":
      return "That name is already in use in this namespace; choose another.";
    case "INVALID_NAME":
      return "Use 1 to 40 lowercase letters, digits and dashes, starting with a letter and not ending with a dash. Names starting with studio- are reserved.";
    case "PREREQUISITES_MISSING":
      return "This namespace is missing something studio needs to publish. Fix the items in the banner, then try again.";
    case "MAIN_CONFLICT":
      return "main changed outside studio and conflicts with the draft. Open the editor to merge it, then publish.";
    case "UNRESOLVED_CONFLICTS":
      return "The draft still has merge conflicts. Open the editor and resolve them before publishing.";
    case "INVALID_APP":
      return `The app's rcs-app.yaml is not valid: ${e.message}`;
    case "LOCKED":
      return `${typeof e.details.owner === "string" ? e.details.owner : "Someone"} is editing until ${time(e.details.expiresAt)}.`;
    case "ROUND_RUNNING":
      return "A change is still being made; wait for it or cancel it.";
    default:
      return e.message;
  }
}
