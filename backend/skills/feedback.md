# Historical feedback

Write short, actionable lessons supported by the supplied evaluation and sales evidence. Produce one machine-level lesson with the empty SKU ID. Produce exactly one additional lesson for each SKU ID listed in `sku_observations`. When a listed SKU lacks usable observations, say what evidence is missing and avoid a recommendation that depends on it. If no SKU is listed, return only the machine-level lesson.

Summarize combinations of price, discount, stock, velocity, validation outcomes, and observed sale margins when available. Describe expiry using quantities or risk levels without quoting batch dates. Realized profit and estimated impact are distinct. Describe correlation as observation and avoid causal claims or generalizing from small samples. A lesson can explicitly state that no reliable effect can be estimated from the available history. Do not invent evaluation IDs or metrics.
