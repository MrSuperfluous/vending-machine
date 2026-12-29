export const count = new Intl.NumberFormat("en-IN", {
  maximumFractionDigits: 1,
});

const seconds = new Intl.NumberFormat("en-IN", { maximumFractionDigits: 2 });
const percent = new Intl.NumberFormat("en-IN", {
  style: "percent",
  maximumFractionDigits: 1,
});

export function duration(value: number | null) {
  if (value == null) return "—";
  return value >= 1000
    ? `${seconds.format(value / 1000)} s`
    : `${count.format(value)} ms`;
}

export function rate(value: number | null) {
  return value == null ? "—" : percent.format(value);
}
