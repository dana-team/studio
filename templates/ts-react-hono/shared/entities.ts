// One interface per entity in rcs-app.yaml, shared by the server and the web app.
export interface Note {
  title: string;
  done?: boolean;
}
