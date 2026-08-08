import { useMemo, useState } from "react";
import { useNavigate } from "react-router";
import {
  Alert,
  Box,
  Button,
  Chip,
  FormControlLabel,
  IconButton,
  MenuItem,
  Stack,
  Switch,
  TextField,
  Tooltip,
  Typography,
} from "@mui/material";
import BlockIcon from "@mui/icons-material/Block";
import LockOpenIcon from "@mui/icons-material/LockOpen";
import HistoryIcon from "@mui/icons-material/History";
import GppBadIcon from "@mui/icons-material/GppBad";
import { DataGrid, GridColDef, GridRenderCellParams } from "@mui/x-data-grid";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import {
  Action,
  apiErrorMessage,
  BlockEntry,
  deleteBlock,
  listBlocks,
  Source,
} from "../api";
import { fmtDate, reasonNote, untilLabel } from "../format";
import BlockDialog from "../components/BlockDialog";
import ConfirmDialog from "../components/ConfirmDialog";

const ACTION_COLOR: Record<Action, "error" | "success"> = {
  blocked: "error",
  unblocked: "success",
};

const SOURCE_COLOR: Record<Source, "primary" | "secondary"> = {
  dashboard: "primary",
  scoring: "secondary",
};

export default function BlocksPage() {
  const navigate = useNavigate();
  const qc = useQueryClient();

  const [q, setQ] = useState("");
  const [source, setSource] = useState<Source | "">("");
  const [action, setAction] = useState<Action | "">("");
  const [activeOnly, setActiveOnly] = useState(true);
  const [paginationModel, setPaginationModel] = useState({ page: 0, pageSize: 50 });
  const [blockOpen, setBlockOpen] = useState(false);
  const [unblockTarget, setUnblockTarget] = useState<string | null>(null);

  const params = {
    q: q || undefined,
    source: source || undefined,
    action: action || undefined,
    active: activeOnly ? true : undefined,
    limit: paginationModel.pageSize,
    offset: paginationModel.page * paginationModel.pageSize,
  };

  const blocks = useQuery({
    queryKey: ["blocks", params],
    queryFn: () => listBlocks(params),
    refetchInterval: 5_000,
  });

  const unblock = useMutation({
    mutationFn: (value: string) => deleteBlock(value, "unblocked from dashboard"),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ["blocks"] });
      setUnblockTarget(null);
    },
  });

  const columns = useMemo<GridColDef<BlockEntry>[]>(
    () => [
      { field: "value", headerName: "IP address", flex: 1, minWidth: 170, cellClassName: "mono" },
      {
        field: "action",
        headerName: "Action",
        width: 120,
        renderCell: (p: GridRenderCellParams<BlockEntry>) => (
          <Chip size="small" label={p.row.action} color={ACTION_COLOR[p.row.action]} />
        ),
      },
      {
        field: "source",
        headerName: "Source",
        width: 140,
        renderCell: (p: GridRenderCellParams<BlockEntry>) => (
          <Chip size="small" variant="outlined" label={p.row.source} color={SOURCE_COLOR[p.row.source]} />
        ),
      },
      {
        field: "block_to",
        headerName: "Expires",
        width: 140,
        renderCell: (p: GridRenderCellParams<BlockEntry>) => (
          <Tooltip title={`${fmtDate(p.row.block_from)} → ${fmtDate(p.row.block_to)}`}>
            <span>{untilLabel(p.row.block_to)}</span>
          </Tooltip>
        ),
      },
      {
        field: "reason",
        headerName: "Reason",
        flex: 1,
        minWidth: 160,
        sortable: false,
        valueGetter: (_: unknown, row: BlockEntry) => reasonNote(row.reason),
      },
      ...(activeOnly
        ? []
        : [
            {
              field: "active",
              headerName: "Active",
              width: 100,
              renderCell: (p: GridRenderCellParams<BlockEntry>) =>
                p.row.active ? (
                  <Chip size="small" label="active" color="error" />
                ) : (
                  <Chip
                    size="small"
                    label={p.row.action === "unblocked" ? "unblocked" : "expired"}
                    variant="outlined"
                  />
                ),
            } as GridColDef<BlockEntry>,
          ]),
      {
        field: "actions",
        headerName: "Actions",
        sortable: false,
        filterable: false,
        width: 110,
        renderCell: (p: GridRenderCellParams<BlockEntry>) => (
          <Stack direction="row">
            <Tooltip title="History">
              <IconButton size="small" onClick={() => navigate(`/blocks/${encodeURIComponent(p.row.value)}`)}>
                <HistoryIcon fontSize="small" />
              </IconButton>
            </Tooltip>
            {p.row.active && (
              <Tooltip title="Unblock">
                <IconButton size="small" color="success" onClick={() => setUnblockTarget(p.row.value)}>
                  <LockOpenIcon fontSize="small" />
                </IconButton>
              </Tooltip>
            )}
          </Stack>
        ),
      },
    ],
    [navigate, activeOnly]
  );

  return (
    <Box>
      <Stack direction="row" alignItems="center" justifyContent="space-between" sx={{ mb: 3 }}>
        <Stack direction="row" alignItems="center" spacing={1}>
          <GppBadIcon color="primary" />
          <Typography variant="h4">Blocked IPs</Typography>
        </Stack>
        <Button variant="contained" color="error" startIcon={<BlockIcon />} onClick={() => setBlockOpen(true)}>
          Block IP
        </Button>
      </Stack>

      <Stack direction={{ xs: "column", sm: "row" }} spacing={2} sx={{ mb: 2 }} alignItems="center">
        <TextField
          size="small"
          label="Search"
          placeholder="substring of IP"
          value={q}
          onChange={(e) => setQ(e.target.value)}
          sx={{ minWidth: 220 }}
        />
        <TextField
          size="small"
          select
          label="Source"
          value={source}
          onChange={(e) => setSource(e.target.value as Source | "")}
          sx={{ minWidth: 140 }}
        >
          <MenuItem value="">all</MenuItem>
          <MenuItem value="dashboard">dashboard</MenuItem>
          <MenuItem value="scoring">scoring</MenuItem>
        </TextField>
        <TextField
          size="small"
          select
          label="Action"
          value={action}
          onChange={(e) => setAction(e.target.value as Action | "")}
          sx={{ minWidth: 140 }}
        >
          <MenuItem value="">all</MenuItem>
          <MenuItem value="blocked">blocked</MenuItem>
          <MenuItem value="unblocked">unblocked</MenuItem>
        </TextField>
        <FormControlLabel
          control={<Switch checked={activeOnly} onChange={(e) => setActiveOnly(e.target.checked)} />}
          label="Active only"
        />
      </Stack>

      {blocks.isError && (
        <Alert severity="error" sx={{ mb: 2 }}>
          {apiErrorMessage(blocks.error)}
        </Alert>
      )}
      {unblock.isError && (
        <Alert severity="error" sx={{ mb: 2 }} onClose={() => unblock.reset()}>
          {apiErrorMessage(unblock.error)}
        </Alert>
      )}

      <Box sx={{ height: 600, bgcolor: "background.paper", borderRadius: 2 }}>
        <DataGrid
          rows={blocks.data?.items ?? []}
          columns={columns}
          getRowId={(r) => r.value}
          loading={blocks.isLoading}
          disableRowSelectionOnClick
          paginationMode="server"
          rowCount={blocks.data?.total ?? 0}
          paginationModel={paginationModel}
          onPaginationModelChange={setPaginationModel}
          pageSizeOptions={[25, 50, 100]}
        />
      </Box>

      <BlockDialog open={blockOpen} onClose={() => setBlockOpen(false)} />
      <ConfirmDialog
        open={unblockTarget !== null}
        title={`Unblock ${unblockTarget ?? ""}?`}
        text="Writes an unblock tombstone to the history and removes the entry from the edge blocklist."
        confirmLabel="Unblock"
        pending={unblock.isPending}
        onConfirm={() => unblockTarget && unblock.mutate(unblockTarget)}
        onClose={() => setUnblockTarget(null)}
      />
    </Box>
  );
}
