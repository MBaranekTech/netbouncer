import { useMemo } from "react";
import { useNavigate, useParams } from "react-router";
import { Alert, Box, Button, Chip, Link, Stack, Typography } from "@mui/material";
import ArrowBackIcon from "@mui/icons-material/ArrowBack";
import { DataGrid, GridColDef, GridRenderCellParams } from "@mui/x-data-grid";
import { useQuery } from "@tanstack/react-query";
import { apiErrorMessage, getRangeHistory, RangeEntry } from "../api";
import { fmtDate } from "../format";
import { sblUrl } from "./RangesPage";

type HistoryRow = RangeEntry & { id: number };

// Read-only history of one feed-managed CIDR range (rows = listing changes).
export default function RangeDetailPage() {
  const params = useParams();
  const cidr = decodeURIComponent(params.value ?? "");
  const navigate = useNavigate();

  const history = useQuery({
    queryKey: ["range-history", cidr],
    queryFn: () => getRangeHistory(cidr),
    refetchInterval: 5_000,
  });

  // History arrives oldest-first; show the latest change on top.
  const rows = useMemo<HistoryRow[]>(
    () => (history.data ?? []).map((e, i) => ({ ...e, id: i })).reverse(),
    [history.data]
  );
  const latest = rows[0];

  const columns: GridColDef<HistoryRow>[] = [
    {
      field: "created_at",
      headerName: "Changed at",
      width: 180,
      valueGetter: (_: unknown, row: HistoryRow) => fmtDate(row.created_at),
    },
    {
      field: "deleted",
      headerName: "Change",
      width: 120,
      renderCell: (p: GridRenderCellParams<HistoryRow>) =>
        p.row.deleted ? (
          <Chip size="small" label="delisted" color="success" variant="outlined" />
        ) : (
          <Chip size="small" label="listed" color="error" />
        ),
    },
    {
      field: "source",
      headerName: "Source",
      width: 165,
      renderCell: (p: GridRenderCellParams<HistoryRow>) => (
        <Chip size="small" variant="outlined" label={p.row.source} />
      ),
    },
    {
      field: "reason",
      headerName: "Listing",
      flex: 1,
      minWidth: 200,
      sortable: false,
      renderCell: (p: GridRenderCellParams<HistoryRow>) => {
        const sblid = typeof p.row.reason?.sblid === "string" ? p.row.reason.sblid : "";
        const rir = typeof p.row.reason?.rir === "string" ? p.row.reason.rir : "";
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
  ];

  return (
    <Box>
      <Stack direction="row" alignItems="center" spacing={1} sx={{ mb: 3 }}>
        <Button startIcon={<ArrowBackIcon />} onClick={() => navigate(-1)}>
          Back
        </Button>
        <Typography variant="h4" className="mono">
          {cidr}
        </Typography>
        {latest &&
          (latest.active ? (
            <Chip label="active" color="error" />
          ) : (
            <Chip label="delisted" variant="outlined" />
          ))}
      </Stack>

      {history.data?.length === 0 && (
        <Alert severity="info" sx={{ mb: 3 }}>
          No feed record exists for this range.
        </Alert>
      )}

      <Typography variant="h6" sx={{ mb: 1 }}>
        Listing history
      </Typography>
      {history.isError ? (
        <Alert severity="error">{apiErrorMessage(history.error)}</Alert>
      ) : (
        <Box sx={{ height: 480, bgcolor: "background.paper", borderRadius: 2 }}>
          <DataGrid rows={rows} columns={columns} loading={history.isLoading} disableRowSelectionOnClick />
        </Box>
      )}
    </Box>
  );
}
