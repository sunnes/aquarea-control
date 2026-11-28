# Electricity prices

The Tasks page shows what you pay per kWh, built like [börsihind.ee](https://börsihind.ee/): the Nord Pool
day-ahead price for Estonia plus 24% VAT, the Elektrilevi Võrk 1 network fee, the renewable energy and supply
security fees, excise and your seller margin, as stacked bars (one per 15 minutes, c/kWh with VAT). The rates
are under **Settings → Electricity price**, prefilled with börsihind.ee's values; past days use the current
rates. ◀ and ▶ move a day back or forward through the stored days; tap or hover a bar for its parts.

Only today's and tomorrow's prices are fetched. Every fetched price stays in the database (nothing deletes
them), so the history grows by a day each day; past days are not fetched, and days missed while the service
was down stay empty. By default
(**Automatic**) it checks every 30 minutes and fetches only when today is missing or, after 14:00 Tallinn time,
when tomorrow is missing. **Settings → Electricity price → When prices are fetched** changes that: **Every…**
fetches today and tomorrow every 15 min to 24 h, **At times** fetches them daily at up to 8 set times (in
`TIMEZONE`), and **Off** stops automatic fetching (**Fetch now** still works). It shows the last fetch (or
its error) and the next one. Prices come from one source at a time. **Where prices come from → Source** picks
it: **Elering** (default; Estonia's grid operator republishes the Nord Pool day-ahead price, one request per
fetch) or **Nord Pool** (the exchange's data portal, one request per delivery day). There is no fallback and no
merging: a failed fetch is retried at the next scheduled one. The URL field below overrides the chosen source's
address; empty uses its default (Elering's from `PRICES_URL`). Each source is a small plugin in
`internal/prices` that registers itself (`Register` in an `init` function), so another one is one file. `PRICES_URL=off` turns
fetching off for the whole server. Hide the chart with the switch at the top of **Settings → Electricity price**
(prices are still collected).

[← README](../README.md)
