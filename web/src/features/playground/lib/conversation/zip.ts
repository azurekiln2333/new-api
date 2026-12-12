/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/

/**
 * Bounded ZIP32 codec for the playground session archive.
 *
 * Export writes STORED (method 0) entries only, so the archive is a plain ZIP
 * that any tool can open without a compression dependency. Import reads STORED
 * entries unconditionally and method-8 (raw DEFLATE) entries when the runtime
 * exposes `DecompressionStream('deflate-raw')`; it never silently treats a
 * malformed archive as empty.
 *
 * Every size is validated before expansion, names are rejected rather than
 * sanitized, and CRC32 is checked against the expanded bytes.
 */

export const ZIP_MAX_ENTRIES = 101
export const ZIP_MAX_ENTRY_BYTES = 4 * 1024 * 1024
export const ZIP_MAX_TOTAL_BYTES = 32 * 1024 * 1024
export const ZIP_MAX_FILE_BYTES = 16 * 1024 * 1024
export const ZIP_MAX_COMMENT_BYTES = 64 * 1024

const LOCAL_SIGNATURE = 0x04034b50
const CENTRAL_SIGNATURE = 0x02014b50
const EOCD_SIGNATURE = 0x06054b50
const METHOD_STORED = 0
const METHOD_DEFLATE = 8
const UTF8_FLAG = 0x0800

export type ZipErrorCode =
  | 'not-zip'
  | 'truncated'
  | 'unsupported'
  | 'invalid'
  | 'too-large'
  | 'duplicate'
  | 'crc'

export class ZipError extends Error {
  readonly code: ZipErrorCode

  constructor(code: ZipErrorCode, message: string) {
    super(message)
    this.name = 'ZipError'
    this.code = code
  }
}

export interface ZipInputFile {
  name: string
  data: Uint8Array
}

export interface ZipEntry {
  name: string
  data: Uint8Array
}

const CRC32_TABLE = (() => {
  const table = new Uint32Array(256)
  for (let index = 0; index < 256; index += 1) {
    let value = index
    for (let bit = 0; bit < 8; bit += 1) {
      value = value & 1 ? 0xedb88320 ^ (value >>> 1) : value >>> 1
    }
    table[index] = value >>> 0
  }
  return table
})()

export function crc32(bytes: Uint8Array): number {
  let crc = 0xffffffff
  for (const byte of bytes) {
    crc = CRC32_TABLE[(crc ^ byte) & 0xff] ^ (crc >>> 8)
  }
  return (crc ^ 0xffffffff) >>> 0
}

function assertSafeName(name: string): void {
  if (name.length === 0 || name.length > 255) {
    throw new ZipError('invalid', 'Archive entry name has an invalid length.')
  }
  const hasControlCharacter = [...name].some((character) => {
    const code = character.codePointAt(0) ?? 0
    return code < 0x20 || code === 0x7f
  })
  if (
    name.includes('/') ||
    name.includes('\\') ||
    name.startsWith('.') ||
    hasControlCharacter
  ) {
    throw new ZipError('invalid', `Unsafe archive entry name: ${name}`)
  }
}

/** Write a deterministic STORED ZIP32 archive. */
export function createStoredZip(files: ZipInputFile[]): Uint8Array {
  if (files.length === 0) {
    throw new ZipError('invalid', 'Cannot archive zero files.')
  }
  if (files.length > ZIP_MAX_ENTRIES) {
    throw new ZipError('too-large', 'Archive has too many entries.')
  }

  const encoder = new TextEncoder()
  const localParts: Uint8Array[] = []
  const centralParts: Uint8Array[] = []
  let offset = 0
  let totalBytes = 0

  for (const file of files) {
    assertSafeName(file.name)
    const nameBytes = encoder.encode(file.name)
    const size = file.data.byteLength
    totalBytes += size
    if (size > ZIP_MAX_ENTRY_BYTES || totalBytes > ZIP_MAX_TOTAL_BYTES) {
      throw new ZipError('too-large', 'Archive exceeds the size limit.')
    }
    const checksum = crc32(file.data)

    const local = new Uint8Array(30 + nameBytes.length + size)
    const localView = new DataView(local.buffer)
    localView.setUint32(0, LOCAL_SIGNATURE, true)
    localView.setUint16(4, 20, true)
    localView.setUint16(6, UTF8_FLAG, true)
    localView.setUint16(8, METHOD_STORED, true)
    localView.setUint16(10, 0, true)
    localView.setUint16(12, 0, true)
    localView.setUint32(14, checksum, true)
    localView.setUint32(18, size, true)
    localView.setUint32(22, size, true)
    localView.setUint16(26, nameBytes.length, true)
    localView.setUint16(28, 0, true)
    local.set(nameBytes, 30)
    local.set(file.data, 30 + nameBytes.length)
    localParts.push(local)

    const central = new Uint8Array(46 + nameBytes.length)
    const centralView = new DataView(central.buffer)
    centralView.setUint32(0, CENTRAL_SIGNATURE, true)
    centralView.setUint16(4, 20, true)
    centralView.setUint16(6, 20, true)
    centralView.setUint16(8, UTF8_FLAG, true)
    centralView.setUint16(10, METHOD_STORED, true)
    centralView.setUint16(12, 0, true)
    centralView.setUint16(14, 0, true)
    centralView.setUint32(16, checksum, true)
    centralView.setUint32(20, size, true)
    centralView.setUint32(24, size, true)
    centralView.setUint16(28, nameBytes.length, true)
    centralView.setUint16(30, 0, true)
    centralView.setUint16(32, 0, true)
    centralView.setUint16(34, 0, true)
    centralView.setUint16(36, 0, true)
    centralView.setUint32(38, 0, true)
    centralView.setUint32(42, offset, true)
    central.set(nameBytes, 46)
    centralParts.push(central)

    offset += local.byteLength
  }

  const centralOffset = offset
  const centralSize = centralParts.reduce(
    (sum, part) => sum + part.byteLength,
    0
  )
  const end = new Uint8Array(22)
  const endView = new DataView(end.buffer)
  endView.setUint32(0, EOCD_SIGNATURE, true)
  endView.setUint16(4, 0, true)
  endView.setUint16(6, 0, true)
  endView.setUint16(8, files.length, true)
  endView.setUint16(10, files.length, true)
  endView.setUint32(12, centralSize, true)
  endView.setUint32(16, centralOffset, true)
  endView.setUint16(20, 0, true)

  const outputSize = offset + centralSize + end.byteLength
  if (outputSize > ZIP_MAX_FILE_BYTES) {
    throw new ZipError('too-large', 'ZIP archive exceeds the file size limit.')
  }
  const output = new Uint8Array(outputSize)
  let cursor = 0
  for (const part of localParts) {
    output.set(part, cursor)
    cursor += part.byteLength
  }
  for (const part of centralParts) {
    output.set(part, cursor)
    cursor += part.byteLength
  }
  output.set(end, cursor)
  return output
}

function findEndOfCentralDirectory(view: DataView): number {
  const length = view.byteLength
  if (length < 22) {
    throw new ZipError('not-zip', 'File is too small to be a ZIP archive.')
  }
  const scanStart = Math.max(0, length - 22 - ZIP_MAX_COMMENT_BYTES)
  for (let index = length - 22; index >= scanStart; index -= 1) {
    if (view.getUint32(index, true) !== EOCD_SIGNATURE) continue
    const commentLength = view.getUint16(index + 20, true)
    if (index + 22 + commentLength !== length) continue
    return index
  }
  throw new ZipError(
    'not-zip',
    'ZIP end-of-central-directory record not found.'
  )
}

export function isZipBytes(bytes: Uint8Array): boolean {
  if (bytes.byteLength < 4) return false
  const signature =
    bytes[0] | (bytes[1] << 8) | (bytes[2] << 16) | (bytes[3] << 24)
  return signature === LOCAL_SIGNATURE || signature === EOCD_SIGNATURE
}

interface CentralEntry {
  name: string
  flags: number
  dataLimit: number
  method: number
  compressedSize: number
  uncompressedSize: number
  crc: number
  localOffset: number
}

async function inflateRaw(data: Uint8Array): Promise<Uint8Array> {
  const streamConstructor = (
    globalThis as { DecompressionStream?: typeof DecompressionStream }
  ).DecompressionStream
  if (!streamConstructor) {
    throw new ZipError(
      'unsupported',
      'This browser cannot read compressed ZIP entries.'
    )
  }

  let stream: DecompressionStream
  try {
    stream = new streamConstructor('deflate-raw')
  } catch {
    throw new ZipError(
      'unsupported',
      'This browser cannot read compressed ZIP entries.'
    )
  }

  const source = new Blob([data as BlobPart]).stream()
  const decompressed = source.pipeThrough(stream)
  const reader = decompressed.getReader()
  const chunks: Uint8Array[] = []
  let total = 0
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      total += value.byteLength
      if (total > ZIP_MAX_ENTRY_BYTES) {
        await reader.cancel()
        throw new ZipError('too-large', 'ZIP entry expands past the limit.')
      }
      chunks.push(value)
    }
  } finally {
    reader.releaseLock()
  }

  const output = new Uint8Array(total)
  let cursor = 0
  for (const chunk of chunks) {
    output.set(chunk, cursor)
    cursor += chunk.byteLength
  }
  return output
}

function parseCentralDirectory(view: DataView): CentralEntry[] {
  const eocd = findEndOfCentralDirectory(view)
  const entryCount = view.getUint16(eocd + 10, true)
  if (
    view.getUint16(eocd + 4, true) !== 0 ||
    view.getUint16(eocd + 6, true) !== 0
  ) {
    throw new ZipError(
      'unsupported',
      'Multi-disk ZIP archives are not supported.'
    )
  }
  if (
    entryCount === 0 ||
    entryCount === 0xffff ||
    entryCount > ZIP_MAX_ENTRIES
  ) {
    throw new ZipError('invalid', 'ZIP entry count is invalid.')
  }
  const centralSize = view.getUint32(eocd + 12, true)
  const centralOffset = view.getUint32(eocd + 16, true)
  if (centralOffset + centralSize > eocd) {
    throw new ZipError('truncated', 'ZIP central directory exceeds the file.')
  }

  const entries: CentralEntry[] = []
  const seen = new Set<string>()
  let cursor = centralOffset
  for (let index = 0; index < entryCount; index += 1) {
    if (cursor + 46 > view.byteLength) {
      throw new ZipError('truncated', 'ZIP central directory is truncated.')
    }
    if (view.getUint32(cursor, true) !== CENTRAL_SIGNATURE) {
      throw new ZipError('invalid', 'ZIP central directory entry is malformed.')
    }
    const flags = view.getUint16(cursor + 8, true)
    if ((flags & ~UTF8_FLAG) !== 0) {
      throw new ZipError('unsupported', 'Unsupported ZIP entry flags.')
    }
    const method = view.getUint16(cursor + 10, true)
    if (method !== METHOD_STORED && method !== METHOD_DEFLATE) {
      throw new ZipError('unsupported', 'Unsupported ZIP compression method.')
    }
    const compressedSize = view.getUint32(cursor + 20, true)
    const uncompressedSize = view.getUint32(cursor + 24, true)
    const nameLength = view.getUint16(cursor + 28, true)
    const extraLength = view.getUint16(cursor + 30, true)
    const commentLength = view.getUint16(cursor + 32, true)
    if (
      compressedSize === 0xffffffff ||
      uncompressedSize === 0xffffffff ||
      uncompressedSize > ZIP_MAX_ENTRY_BYTES
    ) {
      throw new ZipError('too-large', 'ZIP entry exceeds the size limit.')
    }
    if (compressedSize > ZIP_MAX_ENTRY_BYTES) {
      throw new ZipError('too-large', 'ZIP entry exceeds the size limit.')
    }
    const recordEnd = cursor + 46 + nameLength + extraLength + commentLength
    if (recordEnd > view.byteLength) {
      throw new ZipError(
        'truncated',
        'ZIP central directory entry is truncated.'
      )
    }
    const decoder = new TextDecoder('utf-8', { fatal: true })
    const name = decoder.decode(
      new Uint8Array(view.buffer, view.byteOffset + cursor + 46, nameLength)
    )
    assertSafeName(name)
    if (seen.has(name)) {
      throw new ZipError('duplicate', `Duplicate ZIP entry: ${name}`)
    }
    seen.add(name)
    entries.push({
      name,
      flags,
      dataLimit: centralOffset,
      method,
      compressedSize,
      uncompressedSize,
      crc: view.getUint32(cursor + 16, true),
      localOffset: view.getUint32(cursor + 42, true),
    })
    cursor = recordEnd
  }

  if (cursor !== centralOffset + centralSize) {
    throw new ZipError('invalid', 'ZIP central directory size does not match.')
  }
  return entries.sort((left, right) => left.localOffset - right.localOffset)
}

function readEntryData(view: DataView, entry: CentralEntry): Uint8Array {
  const offset = entry.localOffset
  if (offset + 30 > view.byteLength) {
    throw new ZipError('truncated', 'ZIP local header is truncated.')
  }
  if (view.getUint32(offset, true) !== LOCAL_SIGNATURE) {
    throw new ZipError('invalid', 'ZIP local header is malformed.')
  }
  const nameLength = view.getUint16(offset + 26, true)
  const extraLength = view.getUint16(offset + 28, true)
  const dataStart = offset + 30 + nameLength + extraLength
  const dataEnd = dataStart + entry.compressedSize
  if (dataEnd > entry.dataLimit) {
    throw new ZipError('truncated', 'ZIP entry data exceeds the file.')
  }
  const localName = new TextDecoder('utf-8', { fatal: true }).decode(
    new Uint8Array(view.buffer, view.byteOffset + offset + 30, nameLength)
  )
  if (
    localName !== entry.name ||
    view.getUint16(offset + 6, true) !== entry.flags ||
    view.getUint16(offset + 8, true) !== entry.method ||
    view.getUint32(offset + 14, true) !== entry.crc ||
    view.getUint32(offset + 18, true) !== entry.compressedSize ||
    view.getUint32(offset + 22, true) !== entry.uncompressedSize
  ) {
    throw new ZipError('invalid', 'ZIP local and central headers do not match.')
  }
  return new Uint8Array(
    view.buffer,
    view.byteOffset + dataStart,
    entry.compressedSize
  )
}

async function readEntry(
  view: DataView,
  entry: CentralEntry
): Promise<ZipEntry> {
  const raw = readEntryData(view, entry)
  let data: Uint8Array
  if (entry.method === METHOD_STORED) {
    if (entry.compressedSize !== entry.uncompressedSize) {
      throw new ZipError('invalid', 'STORED ZIP entry has mismatched sizes.')
    }
    data = raw
  } else {
    data = await inflateRaw(raw)
  }
  if (data.byteLength !== entry.uncompressedSize) {
    throw new ZipError('invalid', 'ZIP entry size does not match its header.')
  }
  if (crc32(data) !== entry.crc) {
    throw new ZipError('crc', 'ZIP entry failed its CRC32 check.')
  }
  return { name: entry.name, data }
}

/** Parse a bounded ZIP32 archive, expanding each entry within size limits. */
export async function readZip(bytes: Uint8Array): Promise<ZipEntry[]> {
  if (!isZipBytes(bytes)) {
    throw new ZipError('not-zip', 'The file is not a ZIP archive.')
  }
  if (bytes.byteLength > ZIP_MAX_FILE_BYTES) {
    throw new ZipError('too-large', 'ZIP archive exceeds the total size limit.')
  }
  const view = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength)
  const entries = parseCentralDirectory(view)
  const output: ZipEntry[] = []
  let expandedTotal = 0
  for (const entry of entries) {
    const resolved = await readEntry(view, entry)
    expandedTotal += resolved.data.byteLength
    if (expandedTotal > ZIP_MAX_TOTAL_BYTES) {
      throw new ZipError('too-large', 'ZIP archive exceeds the expanded limit.')
    }
    output.push(resolved)
  }
  return output
}
