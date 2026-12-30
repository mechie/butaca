#!/bin/sh
# Fetches the pinned Chrome for Testing headless shell (linux64) into
# ${XDG_CACHE_HOME:-~/.cache}/butaca-e2e. The e2e tests ask where it is
# with `getchrome.sh path`, so that each checkout uses the version it pins,
# in CI as locally. Shared libraries the system lacks are fetched with
# `apt-get download` (no root needed) and unpacked next to it. Nothing is
# installed system-wide and nothing goes in the repo. Older versions stay,
# as another checkout may be using one: delete its shell-<version> folder
# when none is.
#
# To bump: pick a version from
# https://googlechromelabs.github.io/chrome-for-testing/known-good-versions-with-downloads.json
# (the download URL below is the one listed there for chrome-headless-shell,
# linux64), set version, and set sha256 to `sha256sum` of that zip.
set -eu

version=159.0.8154.112
sha256=698e182d4e1144476a76e1453057a7cd8b4a5532270ff8813942df620b02a802

dir="${XDG_CACHE_HOME:-$HOME/.cache}/butaca-e2e"
launcher="$dir/shell-$version/chrome"
if [ "${1-}" = path ]; then
	printf '%s\n' "$launcher" # echo may read a backslash in it
	exit
fi
mkdir -p "$dir"
cd "$dir"
# One at a time: every checkout shares this folder.
exec 9>lock
flock 9

bin="$dir/shell-$version/chrome-headless-shell-linux64/chrome-headless-shell"
if [ ! -x "$bin" ]; then
	echo "downloading chrome-headless-shell $version"
	curl -fsSL -o shell.zip "https://storage.googleapis.com/chrome-for-testing-public/$version/linux64/chrome-headless-shell-linux64.zip"
	if ! echo "$sha256  shell.zip" | sha256sum -c --quiet -; then
		echo "shell.zip: sha256 $(sha256sum shell.zip | cut -d' ' -f1), want $sha256" >&2
		rm shell.zip
		exit 1
	fi
	rm -rf unzipped "shell-$version"
	if command -v unzip >/dev/null; then
		unzip -q shell.zip -d unzipped
	else
		python3 -I -m zipfile -e shell.zip unzipped
		chmod +x "unzipped/${bin#"$dir/shell-$version/"}"
	fi
	mv unzipped "shell-$version" # last: one cut short is fetched again
	rm shell.zip
fi

libs="$dir/libs/usr/lib/x86_64-linux-gnu"
missing=$(LD_LIBRARY_PATH="$libs" ldd "$bin" | awk '/not found/ {print $1}')
if [ -n "$missing" ]; then
	pkgs=""
	for lib in $missing; do
		case "$lib" in
		libnss3.so | libnssutil3.so | libsmime3.so) pkg=libnss3 ;;
		libnspr4.so | libplc4.so | libplds4.so) pkg=libnspr4 ;;
		libasound.so.2) pkg=libasound2t64 ;;
		libgbm.so.1) pkg=libgbm1 ;;
		libxkbcommon.so.0) pkg=libxkbcommon0 ;;
		libdrm.so.2) pkg=libdrm2 ;;
		libXcomposite.so.1) pkg=libxcomposite1 ;;
		libXdamage.so.1) pkg=libxdamage1 ;;
		libXrandr.so.2) pkg=libxrandr2 ;;
		libXfixes.so.3) pkg=libxfixes3 ;;
		libatk-1.0.so.0) pkg=libatk1.0-0t64 ;;
		libatk-bridge-2.0.so.0) pkg=libatk-bridge2.0-0t64 ;;
		libcups.so.2) pkg=libcups2t64 ;;
		*)
			echo "missing $lib: install the package that has it (see $(dirname "$bin")/deb.deps)" >&2
			exit 1
			;;
		esac
		case " $pkgs " in *" $pkg "*) ;; *) pkgs="$pkgs $pkg" ;; esac
	done
	echo "fetching libraries:$pkgs"
	mkdir -p debs
	(cd debs && apt-get download $pkgs)
	for deb in debs/*.deb; do dpkg-deb -x "$deb" libs; done
	rm -rf debs
	still=$(LD_LIBRARY_PATH="$libs" ldd "$bin" | awk '/not found/ {print $1}')
	if [ -n "$still" ]; then
		echo "still missing: $still" >&2
		exit 1
	fi
fi

# quoted is a path as the launcher has it, whatever is in it.
quoted() { printf "'%s'" "$(printf %s "$1" | sed "s/'/'\\\\''/g")"; }
if [ -d "$libs" ]; then
	cat >"$launcher.new" <<EOF
#!/bin/sh
LD_LIBRARY_PATH=$(quoted "$libs")"\${LD_LIBRARY_PATH:+:\$LD_LIBRARY_PATH}" exec $(quoted "$bin") "\$@"
EOF
else
	cat >"$launcher.new" <<EOF
#!/bin/sh
exec $(quoted "$bin") "\$@"
EOF
fi
chmod +x "$launcher.new"
"$launcher.new" --version # before it takes the place of one that works
mv "$launcher.new" "$launcher"
echo "ready: $launcher (the e2e tests find it there; or set BUTACA_E2E_CHROME)"
