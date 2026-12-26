// What `node:path` is on Windows, for `vi.mock("node:path", () => import("./paths.ts"))`, so that these tests run on every
// system. A path that begins with `/` is one of the Mac or the Linux computer that runs the test, such as this repository's.
import { win32 } from "node:path/win32";

const { posix } = win32;
const of = (path = ""): typeof win32 => (path.startsWith("/") ? posix : win32);

export const { delimiter, sep } = win32;
export const basename: typeof win32.basename = (path, end) => of(path).basename(path, end);
export const dirname: typeof win32.dirname = (path) => of(path).dirname(path);
export const extname: typeof win32.extname = (path) => of(path).extname(path);
export const isAbsolute: typeof win32.isAbsolute = (path) => of(path).isAbsolute(path);
export const join: typeof win32.join = (...paths) => of(paths[0]).join(...paths);
export const relative: typeof win32.relative = (from, to) => of(from).relative(from, to);
export const resolve: typeof win32.resolve = (...paths) => of(paths[0]).resolve(...paths);
export { posix, win32 };
