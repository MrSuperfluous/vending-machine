const rupees = new Intl.NumberFormat("en-IN", {
  style: "currency",
  currency: "INR",
});

const localDate = new Intl.DateTimeFormat("en-IN", {
  dateStyle: "medium",
  timeStyle: "short",
  timeZone: "Asia/Kolkata",
});

const preciseDate = new Intl.DateTimeFormat("en-IN", {
  dateStyle: "medium",
  timeStyle: "medium",
  timeZone: "Asia/Kolkata",
});

export function timestamp(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime())
    ? "Unavailable"
    : preciseDate.format(date);
}

export function money(minor: number) {
  return rupees.format(minor / 100);
}

export function dateTime(value: string) {
  const date = new Date(value);
  return Number.isNaN(date.getTime()) ? "Unavailable" : localDate.format(date);
}

export function words(value: string) {
  const text = value.replaceAll("_", " ").replaceAll("-", " ");
  return text.slice(0, 1).toUpperCase() + text.slice(1);
}
