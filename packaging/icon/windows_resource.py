"""Writes PNG files as the icon of a Windows program, in a .syso file that Go links by itself.

Usage: windows_resource.py <output.syso> <size>.png...
"""
import pathlib
import struct
import sys

RT_ICON, RT_GROUP_ICON, ENGLISH_US = 3, 14, 0x409
GROUP_ID = 1  # window_windows.go loads the icon by this number
SUBDIRECTORY = 0x80000000
MACHINE_AMD64, RELOCATION_RVA = 0x8664, 3


def directory(entries):
    return struct.pack("<IIHHHH", 0, 0, 0, 0, 0, len(entries)) + b"".join(struct.pack("<II", *e) for e in entries)


def main(output, files):
    images = sorted((int(pathlib.Path(f).stem), pathlib.Path(f).read_bytes()) for f in files)
    group = struct.pack("<HHH", 0, 1, len(images)) + b"".join(
        struct.pack("<BBBBHHIH", size % 256, size % 256, 0, 0, 1, 32, len(data), i)
        for i, (size, data) in enumerate(images, 1))
    resources = [(RT_ICON, i, data) for i, (_, data) in enumerate(images, 1)] + [(RT_GROUP_ICON, GROUP_ID, group)]

    # Layout: type directory, two name directories, language directories, data entries, data.
    n = len(images)
    icons_at = 16 + 2 * 8
    groups_at = icons_at + 16 + n * 8
    languages_at = groups_at + 16 + 8
    entries_at = languages_at + len(resources) * 24
    data_at = entries_at + len(resources) * 16
    tree = directory([(RT_ICON, SUBDIRECTORY | icons_at), (RT_GROUP_ICON, SUBDIRECTORY | groups_at)])
    tree += directory([(i + 1, SUBDIRECTORY | languages_at + i * 24) for i in range(n)])
    tree += directory([(GROUP_ID, SUBDIRECTORY | languages_at + n * 24)])
    tree += b"".join(directory([(ENGLISH_US, entries_at + i * 16)]) for i in range(len(resources)))
    entries = data = b""
    relocations = b""
    for i, (_, _, content) in enumerate(resources):
        relocations += struct.pack("<IIH", entries_at + i * 16, 0, RELOCATION_RVA)
        entries += struct.pack("<IIII", data_at + len(data), len(content), 0, 0)
        data += content + b"\0" * (-len(content) % 8)
    section = tree + entries + data

    raw_at = 20 + 40
    relocations_at = raw_at + len(section)
    symbols_at = relocations_at + len(relocations)
    header = struct.pack("<HHIIIHH", MACHINE_AMD64, 1, 0, symbols_at, 1, 0, 0)
    header += struct.pack("<8sIIIIIIHHI", b".rsrc", 0, 0, len(section), raw_at, relocations_at, 0,
                          len(resources), 0, 0x40000040)  # initialized data, readable
    symbol = struct.pack("<8sIhHBB", b".rsrc", 0, 1, 0, 3, 0)
    pathlib.Path(output).write_bytes(header + section + relocations + symbol + struct.pack("<I", 4))


main(sys.argv[1], sys.argv[2:])
