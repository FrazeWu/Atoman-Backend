package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	timelinecore "atoman/internal/timeline"
)

func TestTimelineRegnalWireContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/v1/timeline/tools/era-convert", ConvertTimelineEra())

	req := httptest.NewRequest(http.MethodGet, "/api/v1/timeline/tools/era-convert?query=%E9%B2%81%E5%83%96%E5%85%AC%E4%BA%8C%E5%8D%81%E5%85%AB%E5%B9%B4", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var resp struct {
		Data []struct {
			InputYear int      `json:"input_year"`
			Year      int      `json:"year"`
			YearLabel string   `json:"year_label"`
			GanZhi    string   `json:"ganzhi"`
			Matches   []string `json:"matches"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotEmpty(t, resp.Data)
	require.Equal(t, -632, resp.Data[0].InputYear)
	require.Equal(t, -632, resp.Data[0].Year)
	require.Contains(t, resp.Data[0].Matches, "鲁僖公二十八年")
	require.Contains(t, resp.Data[0].Matches, "周襄王二十年")

	labels := regnalMatchLabels(timelinecore.LookupYearRegnalInfo(-632).Matches)
	require.Contains(t, labels, "周襄王二十年")
	require.Contains(t, labels, "鲁僖公二十八年")
}
