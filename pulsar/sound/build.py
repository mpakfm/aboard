from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parent
HEAD = 'e.head(t.board,t.seq,t.board_id)'
EVENT = ';window.dispatchEvent(new CustomEvent("ab:head",{detail:{board:t.board,seq:t.seq}}))'


def replace_once(source, marker, replacement, name):
    count = source.count(marker)
    if count != 1:
        raise ValueError(f'{name}: expected one {marker!r}, found {count}')
    return source.replace(marker, replacement)


def build(root=ROOT):
    sound = replace_once(
        (root / 'sound.js').read_text(), '/* INCLUDE_NOTIFY */\n',
        (root / 'notify.js').read_text(), 'sound.js',
    )
    bundles = {}
    for name in ('ru.js', 'en.js'):
        base = (root.parent / name).read_text()
        bundle = replace_once(base, HEAD, HEAD + EVENT, name) + '\n' + sound
        subprocess.run(['node', '--check'], input=bundle, text=True, check=True)
        bundles[root / name] = bundle

    # Check both languages before replacing either output.
    for path, bundle in bundles.items():
        path.write_text(bundle)


if __name__ == '__main__':
    build()
