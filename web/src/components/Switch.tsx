export function Switch({
  checked,
  onChange,
  disabled = false,
  label,
}: {
  checked: boolean;
  onChange: (next: boolean) => void;
  disabled?: boolean;
  label?: string;
}) {
  return (
    <label
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: 10,
        cursor: disabled ? 'not-allowed' : 'pointer',
        opacity: disabled ? 0.55 : 1,
      }}
    >
      <button
        type="button"
        role="switch"
        aria-checked={checked}
        disabled={disabled}
        className={`hv-switch ${checked ? 'on' : ''}`}
        onClick={() => {
          if (!disabled) onChange(!checked);
        }}
      >
        <span className="hv-switch-knob" />
      </button>
      {label && <span style={{ fontSize: 13.5, fontWeight: 500 }}>{label}</span>}
    </label>
  );
}
