// fs.js gives the app's Go code (syscall/fs_js.go) a Node-style fs held
// in memory, for its covers folder, /covers. sw.js keeps the files in
// IndexedDB (demoFS.load, demoFS.changed) and serves /covers/ from here.
// A cover the site shipped is fetched from it the first time Go opens it,
// so nothing is loaded that isn't used. Loaded before wasm_exec.js, which
// only stubs fs when there is none.
"use strict";
(() => {
  const constants = {
    O_RDONLY: 0, O_WRONLY: 1, O_RDWR: 2, O_CREAT: 64, O_EXCL: 128, O_TRUNC: 512, O_APPEND: 1024, O_DIRECTORY: 65536,
  };
  const files = new Map(); // path → {data, mtime}
  const gone = new Set(); // shipped covers removed here
  const dirs = new Set(["/", "/covers", "/tmp"]); // /tmp: big uploads, never kept
  const fds = new Map();
  let nextFd = 3;

  const fail = (code) => Object.assign(new Error(code), { code });
  const parent = (path) => path.slice(0, path.lastIndexOf("/")) || "/";
  const shipped = (path) => /^\/covers\/[a-z0-9][a-z0-9._-]*$/.test(path);

  function stat(path) {
    const dir = dirs.has(path);
    const f = files.get(path);
    if (!dir && !f) return null;
    const size = f ? f.data.length : 0, t = f ? f.mtime : 0;
    return {
      dev: 0, ino: 0, mode: dir ? 0o40755 : 0o100644, nlink: 1, uid: 0, gid: 0, rdev: 0, size,
      blksize: 4096, blocks: Math.ceil(size / 512), atimeMs: t, mtimeMs: t, ctimeMs: t,
      isDirectory: () => dir,
    };
  }

  // find makes sure a shipped cover is here before Go looks at it. Calls
  // for one path share a fetch, and what the app did to the file while it
  // ran wins over it.
  const finding = new Map();
  function find(path) {
    if (files.has(path) || dirs.has(path) || gone.has(path) || !shipped(path)) return Promise.resolve();
    if (!finding.has(path)) {
      finding.set(path, (async () => {
        const res = await fetch(path);
        const data = res.ok ? new Uint8Array(await res.arrayBuffer()) : null;
        if (data && !files.has(path) && !gone.has(path)) files.set(path, { data, mtime: Date.now() });
      })().finally(() => finding.delete(path)));
    }
    return finding.get(path);
  }

  // resize sets a file's length, with room to grow into (f.room, which
  // f.data is the start of), so appending doesn't copy the whole file each
  // time. Bytes it adds are zeros.
  function resize(f, n) {
    if (n > f.data.length) {
      if (!f.room || n > f.room.length) {
        const room = new Uint8Array(Math.max(n, f.data.length * 2));
        room.set(f.data);
        f.room = room;
      } else {
        f.room.fill(0, f.data.length, n);
      }
    }
    f.data = (f.room ?? f.data).subarray(0, n);
  }

  // changed tells sw.js what to keep: the file, null for a removed shipped
  // cover, undefined for nothing.
  function changed(path) {
    if (!path.startsWith("/covers/")) return;
    const f = files.get(path);
    if (f) gone.delete(path); else if (shipped(path)) gone.add(path);
    demoFS.changed(path, f ? f.data.slice() : shipped(path) ? null : undefined); // just the file, not its room
  }

  let out = "";
  const decoder = new TextDecoder();
  const later = (cb, f) => find(f.path ?? "").then(() => f.run(), () => cb(fail("EIO")));

  globalThis.fs = {
    constants,
    writeSync(fd, buf) {
      out += decoder.decode(buf);
      const nl = out.lastIndexOf("\n");
      if (nl !== -1) {
        console.log(out.slice(0, nl));
        out = out.slice(nl + 1);
      }
      return buf.length;
    },
    write(fd, buf, offset, length, position, cb) {
      if (fd === 1 || fd === 2) return cb(null, this.writeSync(fd, buf.subarray(offset, offset + length)));
      const h = fds.get(fd);
      const f = h && files.get(h.path);
      if (!f || !h.write) return cb(fail("EBADF"));
      const at = position ?? (h.append ? f.data.length : h.pos);
      if (at + length > f.data.length) resize(f, at + length);
      f.data.set(buf.subarray(offset, offset + length), at);
      f.mtime = Date.now();
      if (position == null) h.pos = at + length;
      h.dirty = true;
      cb(null, length);
    },
    read(fd, buf, offset, length, position, cb) {
      const h = fds.get(fd);
      const f = h && files.get(h.path);
      if (!f) return cb(fail("EBADF"));
      const at = position ?? h.pos;
      const n = Math.max(0, Math.min(length, f.data.length - at));
      buf.set(f.data.subarray(at, at + n), offset);
      if (position == null) h.pos = at + n;
      cb(null, n);
    },
    open(path, flags, mode, cb) {
      later(cb, { path, run() {
        const fd = nextFd++;
        if (dirs.has(path)) {
          fds.set(fd, { path, pos: 0 });
          return cb(null, fd);
        }
        let f = files.get(path);
        if (f && flags & constants.O_CREAT && flags & constants.O_EXCL) return cb(fail("EEXIST"));
        let dirty = false;
        if (!f) {
          if (!(flags & constants.O_CREAT)) return cb(fail("ENOENT"));
          if (!dirs.has(parent(path))) return cb(fail("ENOENT"));
          f = { data: new Uint8Array(0), mtime: Date.now() };
          files.set(path, f);
          dirty = true;
        } else if (flags & constants.O_TRUNC) {
          f.data = new Uint8Array(0);
          f.room = null;
          dirty = true;
        }
        fds.set(fd, { path, pos: 0, write: (flags & 3) !== 0, append: !!(flags & constants.O_APPEND), dirty });
        cb(null, fd);
      } });
    },
    close(fd, cb) {
      const h = fds.get(fd);
      fds.delete(fd);
      if (h && h.dirty) changed(h.path);
      cb(null);
    },
    fstat(fd, cb) {
      const h = fds.get(fd);
      const s = h && stat(h.path);
      s ? cb(null, s) : cb(fail("EBADF"));
    },
    stat(path, cb) {
      later(cb, { path, run() {
        const s = stat(path);
        s ? cb(null, s) : cb(fail("ENOENT"));
      } });
    },
    lstat(path, cb) { this.stat(path, cb); },
    mkdir(path, perm, cb) {
      if (dirs.has(path) || files.has(path)) return cb(fail("EEXIST"));
      if (!dirs.has(parent(path))) return cb(fail("ENOENT"));
      dirs.add(path);
      cb(null);
    },
    readdir(path, cb) {
      if (!dirs.has(path)) return cb(fail("ENOENT"));
      const names = [...files.keys(), ...dirs].filter((p) => p !== path && parent(p) === path).map((p) => p.slice(path.length + (path === "/" ? 0 : 1)));
      cb(null, names);
    },
    rename(from, to, cb) {
      later(cb, { path: from, run() {
        const f = files.get(from);
        if (!f) return cb(fail("ENOENT"));
        files.set(to, f);
        files.delete(from);
        changed(to);
        changed(from);
        cb(null);
      } });
    },
    unlink(path, cb) {
      later(cb, { path, run() {
        if (!files.delete(path)) return cb(fail("ENOENT"));
        changed(path);
        cb(null);
      } });
    },
    rmdir(path, cb) {
      dirs.delete(path) ? cb(null) : cb(fail("ENOENT"));
    },
    ftruncate(fd, length, cb) {
      const h = fds.get(fd);
      const f = h && files.get(h.path);
      if (!f) return cb(fail("EBADF"));
      resize(f, length);
      h.dirty = true;
      cb(null);
    },
    truncate(path, length, cb) { cb(fail("ENOSYS")); },
    fsync(fd, cb) { cb(null); },
    chmod(path, mode, cb) { cb(null); },
    fchmod(fd, mode, cb) { cb(null); },
    chown(path, uid, gid, cb) { cb(null); },
    fchown(fd, uid, gid, cb) { cb(null); },
    lchown(path, uid, gid, cb) { cb(null); },
    utimes(path, atime, mtime, cb) { cb(null); },
    link(path, to, cb) {
      later(cb, { path, run() {
        const f = files.get(path);
        if (!f) return cb(fail("ENOENT"));
        if (files.has(to) || dirs.has(to)) return cb(fail("EEXIST"));
        if (!dirs.has(parent(to))) return cb(fail("ENOENT"));
        files.set(to, f);
        changed(to);
        cb(null);
      } });
    },
    symlink(path, link, cb) { cb(fail("ENOSYS")); },
    readlink(path, cb) { cb(fail("ENOSYS")); },
  };

  const demoFS = globalThis.demoFS = {
    // load restores what was kept: [path, data or null for a removed
    // shipped cover], over whatever the app did since.
    load(entries) {
      files.clear();
      gone.clear();
      for (const [path, data] of entries) {
        if (data) files.set(path, { data, mtime: 0 }); else gone.add(path);
      }
    },
    // file is a cover for the worker to serve: its bytes, null when removed,
    // undefined when the static host has it.
    file(path) {
      if (files.has(path)) return files.get(path).data;
      return gone.has(path) ? null : undefined;
    },
    changed(path, data) {},
  };
})();
