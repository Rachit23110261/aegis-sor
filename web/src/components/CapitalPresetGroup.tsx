import { CAPITAL_PRESETS } from "../constants/simulation";

interface CapitalPresetGroupProps {
  minCapital: number;
  maxCapital: number;
  disabled: boolean;
  onSelect: (min: number, max: number, label: string) => void;
}

export function CapitalPresetGroup({
  minCapital,
  maxCapital,
  disabled,
  onSelect,
}: CapitalPresetGroupProps) {
  return (
    <div className="soc-field">
      <span className="soc-label">Presets</span>
      <div className="preset-segment" role="group" aria-label="Capital presets">
        {CAPITAL_PRESETS.map((preset) => {
          const isSelected =
            minCapital === preset.min && maxCapital === preset.max;
          return (
            <button
              key={preset.label}
              type="button"
              className={`preset-seg-btn ${isSelected ? "is-selected" : ""}`}
              disabled={disabled}
              onClick={() => onSelect(preset.min, preset.max, preset.label)}
            >
              {preset.label}
            </button>
          );
        })}
      </div>
    </div>
  );
}