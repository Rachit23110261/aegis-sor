export const fmtRupeesFromPaise = (paise: number): string =>
  paise > 0 ? `₹${(paise / 100).toFixed(2)}` : "—";

export const fmtRupees = (val: number): string =>
  `₹${val.toLocaleString("en-IN", {
    minimumFractionDigits: 2,
    maximumFractionDigits: 2,
  })}`;

export const formatCompactINR = (rupees: number): string => {
  if (rupees >= 1_00_00_000) return `₹${(rupees / 1_00_00_000).toFixed(2)} Cr`;
  if (rupees >= 1_00_000) return `₹${(rupees / 1_00_000).toFixed(2)} L`;
  if (rupees >= 1_000) return `₹${(rupees / 1_000).toFixed(1)} K`;
  return `₹${rupees.toFixed(0)}`;
};