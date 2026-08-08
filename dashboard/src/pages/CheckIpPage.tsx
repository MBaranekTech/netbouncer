import { FormEvent, useState } from "react";
import { Link as RouterLink } from "react-router";
import {
  Alert,
  AlertTitle,
  Box,
  Button,
  Card,
  CardContent,
  Chip,
  Link,
  Stack,
  TextField,
  Typography,
} from "@mui/material";
import TravelExploreIcon from "@mui/icons-material/TravelExplore";
import { useQuery } from "@tanstack/react-query";
import { apiErrorMessage, getIpStatus } from "../api";
import { fmtDate, reasonNote } from "../format";
import { sblUrl } from "./RangesPage";

function Field({ label, children }: { label: string; children: React.ReactNode }) {
  return (
    <Box>
      <Typography variant="overline" color="text.secondary">
        {label}
      </Typography>
      <Typography variant="body1">{children}</Typography>
    </Box>
  );
}

// Support tool: a visitor reports a 403 — paste their IP and see which rule
// blocks it (whitelist > exact block > CIDR range > nothing).
export default function CheckIpPage() {
  const [input, setInput] = useState("");
  const [ip, setIp] = useState(""); // submitted value

  const status = useQuery({
    queryKey: ["ip-status", ip],
    queryFn: () => getIpStatus(ip),
    enabled: ip !== "",
    retry: false,
  });

  const submit = (e: FormEvent) => {
    e.preventDefault();
    setIp(input.trim());
  };

  const s = status.data;
  const rule = s?.matched_rule;
  const range = s?.matched_range;
  const sblid = typeof range?.reason?.sblid === "string" ? range.reason.sblid : "";
  const rir = typeof range?.reason?.rir === "string" ? range.reason.rir : "";
  const sblHref = sblUrl(sblid);

  return (
    <Box>
      <Stack direction="row" alignItems="center" spacing={1} sx={{ mb: 3 }}>
        <TravelExploreIcon color="primary" />
        <Typography variant="h4">Check IP</Typography>
      </Stack>

      <Typography variant="body2" color="text.secondary" sx={{ mb: 2 }}>
        Someone reports a 403? Paste their IP address to see whether NetBouncer blocks it and why. The decision
        order is whitelist first, then exact blocks, then feed CIDR ranges (longest prefix wins).
      </Typography>

      <form onSubmit={submit}>
        <Stack direction="row" spacing={2} sx={{ mb: 3 }}>
          <TextField
            size="small"
            label="IP address"
            placeholder="1.2.3.4 or 2001:db8::1"
            value={input}
            onChange={(e) => setInput(e.target.value)}
            sx={{ minWidth: 280 }}
            autoFocus
          />
          <Button type="submit" variant="contained" disabled={!input.trim() || status.isFetching}>
            {status.isFetching ? "Checking…" : "Check"}
          </Button>
        </Stack>
      </form>

      {status.isError && <Alert severity="error">{apiErrorMessage(status.error)}</Alert>}

      {s && s.decision === "allow" && (
        <Alert severity="success">
          <AlertTitle>{s.ip} is whitelisted</AlertTitle>
          The whitelist takes precedence over every block — this IP is never blocked by NetBouncer. A 403 for this
          visitor comes from something else (e.g. ModSecurity or the application itself).
        </Alert>
      )}

      {s && s.decision === "none" && (
        <Alert severity="info">
          <AlertTitle>{s.ip} is not blocked</AlertTitle>
          No active block or range matches this IP. A 403 for this visitor comes from something else (e.g.
          ModSecurity or the application itself).
        </Alert>
      )}

      {s && s.decision === "block" && rule && (
        <Card variant="outlined">
          <CardContent>
            <Stack direction="row" spacing={1} alignItems="center" sx={{ mb: 2 }}>
              <Chip label="blocked" color="error" />
              <Typography variant="h6">Exact block matches {s.ip}</Typography>
            </Stack>
            <Stack direction={{ xs: "column", sm: "row" }} spacing={4} flexWrap="wrap" useFlexGap>
              <Field label="Source">{rule.source}</Field>
              <Field label="Window">
                {fmtDate(rule.block_from)} → {fmtDate(rule.block_to)}
              </Field>
              <Field label="Reason">{reasonNote(rule.reason)}</Field>
              <Field label="Details">
                <Link component={RouterLink} to={`/blocks/${encodeURIComponent(rule.value)}`}>
                  block history
                </Link>
              </Field>
            </Stack>
          </CardContent>
        </Card>
      )}

      {s && s.decision === "block" && !rule && range && (
        <Card variant="outlined">
          <CardContent>
            <Stack direction="row" spacing={1} alignItems="center" sx={{ mb: 2 }}>
              <Chip label="blocked" color="error" />
              <Typography variant="h6">
                {s.ip} falls into blocked range{" "}
                <Box component="span" className="mono">
                  {range.cidr}
                </Box>
              </Typography>
            </Stack>
            <Stack direction={{ xs: "column", sm: "row" }} spacing={4} flexWrap="wrap" useFlexGap>
              <Field label="Source">{range.source}</Field>
              <Field label="Listing">
                {sblid ? (
                  sblHref ? (
                    <Link href={sblHref} target="_blank" rel="noreferrer">
                      {sblid}
                    </Link>
                  ) : (
                    sblid
                  )
                ) : (
                  "—"
                )}
                {rir ? ` (${rir})` : ""}
              </Field>
              <Field label="Listed since">{fmtDate(range.created_at)}</Field>
              <Field label="Details">
                <Link component={RouterLink} to={`/ranges/${encodeURIComponent(range.cidr)}`}>
                  range history
                </Link>
              </Field>
            </Stack>
            <Alert severity="info" sx={{ mt: 2 }}>
              This range comes from an external feed and cannot be edited here. To exempt this one visitor, add
              their IP to the whitelist — it overrides the range at the edge.
            </Alert>
          </CardContent>
        </Card>
      )}
    </Box>
  );
}
