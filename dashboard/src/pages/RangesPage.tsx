import { useMemo, useState } from "react";
import { useNavigate } from "react-router";
import {
  Alert,
  Box,
  Button,
  Card,
  CardContent,
  Chip,
  FormControlLabel,
  IconButton,
  Link,
  Stack,
  Switch,
  TextField,
  Tooltip,
  Typography,
} from "@mui/material";
import BlockIcon from "@mui/icons-material/Block";
import HistoryIcon from "@mui/icons-material/History";
import LockOpenIcon from "@mui/icons-material/LockOpen";
import PublicOffIcon from "@mui/icons-material/PublicOff";
import SyncIcon from "@mui/icons-material/Sync";
import { DataGrid, GridColDef, GridRenderCellParams } from "@mui/x-data-grid";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { apiErrorMessage, deleteRange, listFeeds, listRanges, RangeEntry, syncFeed } from "../api";
import ConfirmDialog from "../components/ConfirmDialog";
import RangeBlockDialog from "../components/RangeBlockDialog";
import { fmtDate } from "../format";

// Spamhaus SBL record lookup — the "why is this range listed" link. The id
// comes from API data, so the href is built only from a strictly validated
// "SBL<digits>" value (nothing attacker-shaped can reach the URL); callers
// render plain text when this returns undefined.
export const sblUrl = (sblid: string): string | undefined => {
  const m = /^SBL(\d{1,12})$/.exec(sblid);
  return m ? `https://www.spamhaus.org/sbl/query/SBL${encodeURIComponent(m[1])}` : undefined;
};

export default function RangesPage() {
  const navigate = useNavigate();
  const qc = useQueryClient();

  const [q, setQ] = useState("");
  const [activeOnly, setActiveOnly] = useState(true);
  const [paginationModel, setPaginationModel] = useState({ page: 0, pageSize: 50 });
  const [blockOpen, setBlockOpen] = useState(false);
  const [unblockTarget, setUnblockTarget] = useState<string | null>(null);

  const params = {
    q: q || undefined,
    active: activeOnly ? true : undefined,
    limit: paginationModel.pageSize,
    offset: paginationModel.page * paginationModel.pageSize,
  };

  const ranges = useQuery({
    queryKey: ["ranges", params],
    queryFn: () => listRanges(params),
    refetchInterval: 5_000,
  });
  const feeds = useQuery({
    queryKey: ["feeds"],
    queryFn: listFeeds,
    refetchInterval: 30_000,
  });
  const feed = feeds.data?.[0];

  // The API runs the sync synchronously — this resolves once applied.
  const sync = useMutation({
    mutationFn: () => syncFeed("spamhaus_drop"),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["ranges"] });
      qc.invalidateQueries({ queryKey: ["feeds"] });
    },
  });

  // Only dashboard-sourced ranges are unblockable; the API refuses feed rows.
  const unblock = useMutation({
    mutationFn: (cidr: string) => deleteRange(cidr),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["ranges"] });
      setUnblockTarget(null);
    },
  });

  const columns = useMemo<GridColDef<RangeEntry>[]>(
    () => [
      {
        field: "cidr",
        headerName: "CIDR range",
        flex: 1,
        minWidth: 190,
        renderCell: (p: GridRenderCellParams<RangeEntry>) => (
          <span className="mono">{p.row.cidr}</span>
        ),
      },
      {
        field: "source",
        headerName: "Source",
        width: 165,
        renderCell: (p: GridRenderCellParams<RangeEntry>) => (
          <Chip size="small" variant="outlined" label={p.row.source} />
        ),
      },
      {
        field: "reason",
        headerName: "Listing",
        flex: 1,
        minWidth: 200,
        sortable: false,
        renderCell: (p: GridRenderCellParams<RangeEntry>) => {
          const sblid = typeof p.row.reason?.sblid === "string" ? p.row.reason.sblid : "";
          const rir = typeof p.row.reason?.rir === "string" ? p.row.reason.rir : "";
          const note = typeof p.row.reason?.note === "string" ? p.row.reason.note : "";
          if (note && !sblid && !rir) return <span>{note}</span>;
          if (!sblid && !rir) return "—";
          const url = sblUrl(sblid);
          return (
            <Stack direction="row" spacing={1} alignItems="center">
              {sblid &&
                (url ? (
                  <Link href={url} target="_blank" rel="noreferrer">
                    {sblid}
                  </Link>
                ) : (
                  <span>{sblid}</span>
                ))}
              {rir && <Chip size="small" variant="outlined" label={rir} />}
            </Stack>
          );
        },
      },
      {
        field: "created_at",
        headerName: "Since",
        width: 180,
        valueGetter: (_: unknown, row: RangeEntry) => fmtDate(row.created_at),
      },
      ...(activeOnly
        ? []
        : [
            {
              field: "active",
              headerName: "Active",
              width: 100,
              renderCell: (p: GridRenderCellParams<RangeEntry>) =>
                p.row.active ? (
                  <Chip size="small" label="active" color="error" />
                ) : (
                  <Chip size="small" label="delisted" variant="outlined" />
                ),
            } as GridColDef<RangeEntry>,
          ]),
      {
        field: "actions",
        headerName: "Actions",
        sortable: false,
        filterable: false,
        width: 120,
        renderCell: (p: GridRenderCellParams<RangeEntry>) => (
          <>
            <Tooltip title="History">
              <IconButton size="small" onClick={() => navigate(`/ranges/${encodeURIComponent(p.row.cidr)}`)}>
                <HistoryIcon fontSize="small" />
              </IconButton>
            </Tooltip>
            {p.row.source === "dashboard" && p.row.active && (
              <Tooltip title="Unblock range">
                <IconButton size="small" color="success" onClick={() => setUnblockTarget(p.row.cidr)}>
                  <LockOpenIcon fontSize="small" />
                </IconButton>
              </Tooltip>
            )}
          </>
        ),
      },
    ],
    [navigate, activeOnly]
  );

  return (
    <Box>
      <Stack direction="row" alignItems="center" justifyContent="space-between" sx={{ mb: 3 }}>
        <Stack direction="row" alignItems="center" spacing={1}>
          <PublicOffIcon color="primary" />
          <Typography variant="h4">Blocked ranges</Typography>
        </Stack>
        <Stack direction="row" spacing={1}>
          <Button
            variant="outlined"
            startIcon={<SyncIcon />}
            onClick={() => sync.mutate()}
            disabled={sync.isPending}
          >
            {sync.isPending ? "Syncing…" : "Sync feed now"}
          </Button>
          <Button variant="contained" color="error" startIcon={<BlockIcon />} onClick={() => setBlockOpen(true)}>
            Block range
          </Button>
        </Stack>
      </Stack>

      <Card variant="outlined" sx={{ mb: 2 }}>
        <CardContent sx={{ py: 1.5, "&:last-child": { pb: 1.5 } }}>
          <Stack direction={{ xs: "column", sm: "row" }} spacing={3} alignItems={{ sm: "center" }} flexWrap="wrap" useFlexGap>
            <Chip size="small" label="Spamhaus DROP" color="primary" variant="outlined" />
            <Typography variant="body2" color="text.secondary">
              Feed ranges are blocked while listed and delisted automatically; manual (dashboard) ranges stay
              blocked until unblocked here. To exempt a single customer IP, add it to the whitelist.
            </Typography>
            {feed && (
              <Typography variant="body2">
                {feed.records} ranges · last sync {fmtDate(feed.last_success_at)}
                {feed.skipped ? " (skipped — kill switch)" : ""}
              </Typography>
            )}
            {feed?.copyright && (
              <Typography variant="caption" color="text.secondary">
                {feed.copyright}
              </Typography>
            )}
          </Stack>
          {feed?.last_error && (
            <Alert severity="warning" sx={{ mt: 1 }}>
              Last sync failed: {feed.last_error} — the previous snapshot stays enforced.
            </Alert>
          )}
        </CardContent>
      </Card>

      <Stack direction={{ xs: "column", sm: "row" }} spacing={2} sx={{ mb: 2 }} alignItems="center">
        <TextField
          size="small"
          label="Search"
          placeholder="substring of CIDR"
          value={q}
          onChange={(e) => setQ(e.target.value)}
          sx={{ minWidth: 220 }}
        />
        <FormControlLabel
          control={<Switch checked={activeOnly} onChange={(e) => setActiveOnly(e.target.checked)} />}
          label="Active only"
        />
      </Stack>

      {ranges.isError && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {apiErrorMessage(ranges.error)}
        </Alert>
      )}
      {sync.isError && (
        <Alert severity="error" sx={{ mb: 2 }} onClose={() => sync.reset()}>
          {apiErrorMessage(sync.error)}
        </Alert>
      )}
      {unblock.isError && (
        <Alert severity="error" sx={{ mb: 2 }} onClose={() => unblock.reset()}>
          {apiErrorMessage(unblock.error)}
        </Alert>
      )}

      <Box sx={{ height: 600, bgcolor: "background.paper", borderRadius: 2 }}>
        <DataGrid
          rows={ranges.data?.items ?? []}
          columns={columns}
          getRowId={(r) => r.cidr}
          loading={ranges.isLoading}
          disableRowSelectionOnClick
          paginationMode="server"
          rowCount={ranges.data?.total ?? 0}
          paginationModel={paginationModel}
          onPaginationModelChange={setPaginationModel}
          pageSizeOptions={[25, 50, 100]}
        />
      </Box>

      <RangeBlockDialog open={blockOpen} onClose={() => setBlockOpen(false)} />
      <ConfirmDialog
        open={unblockTarget !== null}
        title="Unblock range"
        text={`Unblock ${unblockTarget ?? ""}? Every IP in the range will be allowed again immediately.`}
        confirmLabel="Unblock"
        onConfirm={() => unblockTarget && unblock.mutate(unblockTarget)}
        onClose={() => setUnblockTarget(null)}
        pending={unblock.isPending}
      />
    </Box>
  );
}
