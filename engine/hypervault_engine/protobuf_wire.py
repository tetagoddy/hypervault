"""Zero-dependency bounded Protobuf wire-format encoder and decoder.

Unknown fields are preserved/ignored safely so HyperOS 4.0 extensions
(such as SyncRequest field 8) never break parsing.
"""

from __future__ import annotations

from dataclasses import dataclass
from typing import Dict, List, Sequence, Tuple

WIRE_VARINT = 0
WIRE_FIXED64 = 1
WIRE_BYTES = 2
WIRE_FIXED32 = 5

DEFAULT_MAX_MESSAGE_BYTES = 256 * 1024
DEFAULT_MAX_FIELDS = 512
MAX_VARINT_BYTES = 10


class ProtobufError(ValueError):
    """Raised when a protobuf payload violates wire syntax or bounds."""


@dataclass(frozen=True)
class Field:
    number: int
    wire_type: int
    value: int | bytes


def encode_varint(value: int) -> bytes:
    if value < 0:
        # Encode negative int32/int64 as 64-bit two's complement
        value &= (1 << 64) - 1
    out = bytearray()
    while True:
        byte = value & 0x7F
        value >>= 7
        if value:
            out.append(byte | 0x80)
        else:
            out.append(byte)
            return bytes(out)


def decode_varint(data: bytes, offset: int = 0) -> Tuple[int, int]:
    result = 0
    shift = 0
    for i in range(MAX_VARINT_BYTES):
        idx = offset + i
        if idx >= len(data):
            raise ProtobufError("truncated varint")
        byte = data[idx]
        result |= (byte & 0x7F) << shift
        if not (byte & 0x80):
            return result, idx + 1
        shift += 7
    raise ProtobufError("varint exceeds 10 bytes")


def encode_tag(field_number: int, wire_type: int) -> bytes:
    if field_number <= 0:
        raise ProtobufError(f"invalid field number: {field_number}")
    return encode_varint((field_number << 3) | (wire_type & 0x07))


def encode_uint(field_number: int, value: int, *, omit_zero: bool = True) -> bytes:
    if value < 0:
        raise ProtobufError(f"expected unsigned int for field {field_number}")
    if omit_zero and value == 0:
        return b""
    return encode_tag(field_number, WIRE_VARINT) + encode_varint(value)


def encode_int32(field_number: int, value: int, *, omit_zero: bool = True) -> bytes:
    if not -(1 << 31) <= value < (1 << 31):
        raise ProtobufError(f"int32 out of range for field {field_number}")
    if omit_zero and value == 0:
        return b""
    return encode_tag(field_number, WIRE_VARINT) + encode_varint(value)


def encode_bool(field_number: int, value: bool, *, omit_false: bool = True) -> bytes:
    if omit_false and not value:
        return b""
    return encode_tag(field_number, WIRE_VARINT) + (b"\x01" if value else b"\x00")


def encode_bytes(field_number: int, value: bytes, *, omit_empty: bool = True) -> bytes:
    if not isinstance(value, (bytes, bytearray, memoryview)):
        raise ProtobufError(f"expected bytes for field {field_number}")
    raw = bytes(value)
    if omit_empty and not raw:
        return b""
    return encode_tag(field_number, WIRE_BYTES) + encode_varint(len(raw)) + raw


def encode_string(field_number: int, value: str, *, omit_empty: bool = True) -> bytes:
    if omit_empty and not value:
        return b""
    return encode_bytes(field_number, value.encode("utf-8"), omit_empty=omit_empty)


def encode_message(field_number: int, body: bytes, *, omit_empty: bool = False) -> bytes:
    return encode_bytes(field_number, body, omit_empty=omit_empty)


def decode_fields(
    data: bytes,
    *,
    max_bytes: int = DEFAULT_MAX_MESSAGE_BYTES,
    max_fields: int = DEFAULT_MAX_FIELDS,
) -> List[Field]:
    if not isinstance(data, (bytes, bytearray, memoryview)):
        raise ProtobufError("expected bytes buffer")
    raw = bytes(data)
    if len(raw) > max_bytes:
        raise ProtobufError(f"message exceeds limit ({len(raw)} > {max_bytes})")

    fields: List[Field] = []
    offset = 0
    end = len(raw)
    while offset < end:
        if len(fields) >= max_fields:
            raise ProtobufError(f"field count exceeds limit ({max_fields})")
        tag, offset = decode_varint(raw, offset)
        field_number = tag >> 3
        wire_type = tag & 0x07
        if field_number == 0:
            raise ProtobufError("field number 0 is invalid")

        if wire_type == WIRE_VARINT:
            val, offset = decode_varint(raw, offset)
            fields.append(Field(field_number, wire_type, val))
        elif wire_type == WIRE_FIXED64:
            if offset + 8 > end:
                raise ProtobufError("truncated fixed64")
            fields.append(Field(field_number, wire_type, raw[offset : offset + 8]))
            offset += 8
        elif wire_type == WIRE_BYTES:
            length, offset = decode_varint(raw, offset)
            if length < 0 or offset + length > end:
                raise ProtobufError("truncated length-delimited field")
            fields.append(Field(field_number, wire_type, raw[offset : offset + length]))
            offset += length
        elif wire_type == WIRE_FIXED32:
            if offset + 4 > end:
                raise ProtobufError("truncated fixed32")
            fields.append(Field(field_number, wire_type, raw[offset : offset + 4]))
            offset += 4
        else:
            raise ProtobufError(f"unsupported wire type: {wire_type}")

    return fields


def index_fields(fields: Sequence[Field]) -> Dict[int, List[Field]]:
    indexed: Dict[int, List[Field]] = {}
    for f in fields:
        indexed.setdefault(f.number, []).append(f)
    return indexed


def decode_map(
    data: bytes,
    *,
    max_bytes: int = DEFAULT_MAX_MESSAGE_BYTES,
    max_fields: int = DEFAULT_MAX_FIELDS,
) -> Dict[int, List[Field]]:
    return index_fields(decode_fields(data, max_bytes=max_bytes, max_fields=max_fields))


def first_uint(mapped: Dict[int, List[Field]], number: int, default: int = 0) -> int:
    items = mapped.get(number)
    if not items:
        return default
    field = items[-1]
    if field.wire_type != WIRE_VARINT or not isinstance(field.value, int):
        raise ProtobufError(f"field {number} is not varint")
    return field.value


def first_int32(mapped: Dict[int, List[Field]], number: int, default: int = 0) -> int:
    val = first_uint(mapped, number, default & 0xFFFFFFFF if default < 0 else default)
    val &= 0xFFFFFFFFFFFFFFFF
    if val >= (1 << 63):
        val -= 1 << 64
    if not -(1 << 31) <= val < (1 << 31):
        # Allow standard 32-bit unsigned sign-extension
        low = val & 0xFFFFFFFF
        if low >= (1 << 31):
            return low - (1 << 32)
        raise ProtobufError(f"field {number} int32 out of range")
    return val


def first_bool(mapped: Dict[int, List[Field]], number: int, default: bool = False) -> bool:
    return bool(first_uint(mapped, number, 1 if default else 0))


def first_bytes(mapped: Dict[int, List[Field]], number: int, default: bytes = b"") -> bytes:
    items = mapped.get(number)
    if not items:
        return default
    field = items[-1]
    if field.wire_type != WIRE_BYTES or not isinstance(field.value, bytes):
        raise ProtobufError(f"field {number} is not bytes")
    return field.value


def first_string(mapped: Dict[int, List[Field]], number: int, default: str = "") -> str:
    items = mapped.get(number)
    if not items:
        return default
    field = items[-1]
    if field.wire_type != WIRE_BYTES or not isinstance(field.value, bytes):
        raise ProtobufError(f"field {number} is not string")
    try:
        return field.value.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise ProtobufError(f"field {number} invalid utf-8") from exc


def all_bytes(mapped: Dict[int, List[Field]], number: int) -> List[bytes]:
    out: List[bytes] = []
    for f in mapped.get(number, ()):
        if f.wire_type != WIRE_BYTES or not isinstance(f.value, bytes):
            raise ProtobufError(f"field {number} is not bytes")
        out.append(f.value)
    return out


def describe_protobuf_shape(data: bytes, *, max_depth: int = 3, max_items: int = 24) -> str:
    """Return a zero-secret structural summary (field numbers, small ints, byte lengths only)."""
    try:
        fields = decode_fields(data)
    except ProtobufError:
        return f"non_pb(len={len(data)})"
    parts: List[str] = []
    for f in fields[:max_items]:
        if f.wire_type == WIRE_VARINT and isinstance(f.value, int):
            parts.append(f"f{f.number}={f.value}" if f.value <= 65535 else f"f{f.number}=varint")
        elif f.wire_type == WIRE_FIXED32:
            parts.append(f"f{f.number}=fixed32")
        elif f.wire_type == WIRE_FIXED64:
            parts.append(f"f{f.number}=fixed64")
        elif f.wire_type == WIRE_BYTES and isinstance(f.value, bytes):
            val = f.value
            nested: Optional[str] = None
            if max_depth > 0 and 2 <= len(val) <= 16384 and len(val) not in (32, 65):
                try:
                    sub = decode_fields(val)
                except ProtobufError:
                    sub = []
                if 1 <= len(sub) <= 48 and all(1 <= sf.number <= 64 for sf in sub):
                    nested = describe_protobuf_shape(val, max_depth=max_depth - 1, max_items=max_items)
            if nested is not None:
                parts.append(f"f{f.number}({len(val)})={{{nested}}}")
            else:
                parts.append(f"f{f.number}=bytes({len(val)})")
    if len(fields) > max_items:
        parts.append("...")
    return ",".join(parts)
