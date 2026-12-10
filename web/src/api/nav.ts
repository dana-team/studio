// Full-page navigation, behind an object so tests can replace it.
export const nav = {
  assign(url: string): void {
    window.location.assign(url);
  },
  /** The current path and query. */
  here(): string {
    return window.location.pathname + window.location.search;
  },
};
