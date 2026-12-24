// Calls to the objects of the router's own storage that this isolate made and nobody counted yet: each is a request of
// the free day (files-api.md §3.3, D-504). Both `Control` and a Worker make them, and only `Control` keeps the count.
let made = 0;

export function callMade(): void {
  made += 1;
}

export function takeCalls(): number {
  const n = made;
  made = 0;
  return n;
}
