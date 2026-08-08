import { Navigate, Route, Routes, useLocation } from "react-router";
import { ReactNode } from "react";
import Layout from "./components/Layout";
import BlocksPage from "./pages/BlocksPage";
import BlockDetailPage from "./pages/BlockDetailPage";
import RangesPage from "./pages/RangesPage";
import RangeDetailPage from "./pages/RangeDetailPage";
import CheckIpPage from "./pages/CheckIpPage";
import AllowlistPage from "./pages/AllowlistPage";
import Login from "./pages/Login";
import { getToken } from "./auth";

function RequireAuth({ children }: { children: ReactNode }) {
  const location = useLocation();
  if (!getToken()) return <Navigate to="/login" replace state={{ from: location }} />;
  return <>{children}</>;
}

export default function App() {
  return (
    <Routes>
      <Route path="/login" element={<Login />} />
      <Route
        path="/*"
        element={
          <RequireAuth>
            <Layout>
              <Routes>
                <Route path="/" element={<BlocksPage />} />
                <Route path="/blocks/:value" element={<BlockDetailPage />} />
                <Route path="/ranges" element={<RangesPage />} />
                <Route path="/ranges/:value" element={<RangeDetailPage />} />
                <Route path="/check" element={<CheckIpPage />} />
                <Route path="/allowlist" element={<AllowlistPage />} />
              </Routes>
            </Layout>
          </RequireAuth>
        }
      />
    </Routes>
  );
}
