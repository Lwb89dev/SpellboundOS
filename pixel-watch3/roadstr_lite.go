//go:build linux

package main

import (
	"container/heap"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	chunkKindMap       = 0x23
	mapsDirName        = "maps"
	defaultMapQuotaB   = 512 * 1024 * 1024 // 512 MiB default offline map quota
	maxMapPackageBytes = 32 * 1024 * 1024  // 32 MiB per region package
	offRouteThresholdM = 35.0
	arrivalThresholdM  = 20.0
)

// RoutingProfile enumerates offline Roadstr Lite routing modes (Section 26).
type RoutingProfile string

const (
	RouteWalking RoutingProfile = "walking"
	RouteCycling RoutingProfile = "cycling"
	RouteHiking  RoutingProfile = "hiking"
)

func parseRoutingProfile(s string) (RoutingProfile, error) {
	switch RoutingProfile(strings.ToLower(strings.TrimSpace(s))) {
	case "", RouteWalking:
		return RouteWalking, nil
	case RouteCycling:
		return RouteCycling, nil
	case RouteHiking:
		return RouteHiking, nil
	default:
		return "", fmt.Errorf("unsupported routing profile %q (use walking|cycling|hiking)", s)
	}
}

func profileSpeedMPS(p RoutingProfile) float64 {
	switch p {
	case RouteCycling:
		return 5.0 // 18 km/h
	case RouteHiking:
		return 1.1 // ~4 km/h
	default:
		return 1.35 // ~4.9 km/h
	}
}

// MapBBox defines geographic bounds for an offline map region.
type MapBBox struct {
	MinLat float64 `json:"min_lat"`
	MinLon float64 `json:"min_lon"`
	MaxLat float64 `json:"max_lat"`
	MaxLon float64 `json:"max_lon"`
}

// MapNode is a compact routing graph vertex.
type MapNode struct {
	ID   int     `json:"id"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
	EleM float64 `json:"ele_m,omitempty"`
}

// MapEdge is a compact road/trail segment connecting two MapNodes.
type MapEdge struct {
	From      int     `json:"from"`
	To        int     `json:"to"`
	Name      string  `json:"name,omitempty"`
	DistanceM float64 `json:"distance_m,omitempty"`
	Surface   string  `json:"surface,omitempty"`
	WalkingOK bool    `json:"walking_ok"`
	CyclingOK bool    `json:"cycling_ok"`
	HikingOK  bool    `json:"hiking_ok"`
	OneWay    bool    `json:"one_way,omitempty"`
}

// MapPOI is a locally searchable offline point of interest.
type MapPOI struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Category string  `json:"category"` // water, shelter, bike, clinic, transit, landmark
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
}

// OfflineMapPackage is a companion-preprocessed, checksummed `.sbmap` region file.
// The watch never downloads maps directly over the Internet.
type OfflineMapPackage struct {
	SchemaVersion int              `json:"schema_version"`
	RegionID      string           `json:"region_id"`
	Name          string           `json:"name"`
	Version       string           `json:"version"`
	License       string           `json:"license"`
	Attribution   string           `json:"attribution"`
	BBox          MapBBox          `json:"bbox"`
	Profiles      []RoutingProfile `json:"profiles"`
	Nodes         []MapNode        `json:"nodes"`
	Edges         []MapEdge        `json:"edges"`
	POIs          []MapPOI         `json:"pois,omitempty"`
	SHA256        string           `json:"sha256,omitempty"`
	SizeBytes     int64            `json:"size_bytes,omitempty"`
}

// RouteStep represents one turn-by-turn instruction computed offline on the watch.
type RouteStep struct {
	NodeID    int     `json:"node_id"`
	Maneuver  string  `json:"maneuver"`
	Street    string  `json:"street,omitempty"`
	DistanceM float64 `json:"distance_m"`
	Lat       float64 `json:"lat"`
	Lon       float64 `json:"lon"`
}

// OfflineRoute is an active standalone route computed by the native A* engine.
type OfflineRoute struct {
	RegionID       string         `json:"region_id"`
	Profile        RoutingProfile `json:"profile"`
	DestinationID  int            `json:"destination_id"`
	TotalDistanceM float64        `json:"total_distance_m"`
	ETAMin         uint16         `json:"eta_min"`
	Path           []MapNode      `json:"path"`
	Steps          []RouteStep    `json:"steps"`
	ActiveStepIdx  int            `json:"active_step_idx"`
	OffRoute       bool           `json:"off_route"`
	Arrived        bool           `json:"arrived"`
	RerouteCount   int            `json:"reroute_count"`
}

// RoadstrLiteStatus reports standalone navigation state and explicit location source.
type RoadstrLiteStatus struct {
	LocationSource string        `json:"location_source"` // "gnss" or "unavailable"
	HasGNSSFix     bool          `json:"has_gnss_fix"`
	Lat            float64       `json:"lat,omitempty"`
	Lon            float64       `json:"lon,omitempty"`
	InstalledMaps  int           `json:"installed_maps"`
	ActiveRoute    *OfflineRoute `json:"active_route,omitempty"`
}

// RoadstrLiteEngine provides fully offline routing, POI search, rerouting, and 2D OLED rendering.
type RoadstrLiteEngine struct {
	mu          sync.Mutex
	rt          *osRuntime
	mapsDir     string
	quotaBytes  int64
	packages    map[string]*OfflineMapPackage
	activeRoute *OfflineRoute
	hasFix      bool
	locSource   string
	curLat      float64
	curLon      float64
}

func newRoadstrLiteEngine(rt *osRuntime, mapsDir string, quotaBytes int64) *RoadstrLiteEngine {
	if quotaBytes <= 0 {
		quotaBytes = defaultMapQuotaB
	}
	e := &RoadstrLiteEngine{
		rt:         rt,
		mapsDir:    mapsDir,
		quotaBytes: quotaBytes,
		packages:   make(map[string]*OfflineMapPackage),
		locSource:  "unavailable",
	}
	e.loadInstalledMaps()
	return e
}

func (e *RoadstrLiteEngine) loadInstalledMaps() {
	if e.mapsDir == "" {
		return
	}
	entries, err := os.ReadDir(e.mapsDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".sbmap") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(e.mapsDir, ent.Name()))
		if err != nil {
			continue
		}
		var pkg OfflineMapPackage
		if json.Unmarshal(raw, &pkg) == nil && pkg.SchemaVersion == 1 && pkg.RegionID != "" {
			pkg.SizeBytes = int64(len(raw))
			e.packages[pkg.RegionID] = &pkg
		}
	}
}

// InstallMapPackage validates schema, license/attribution, SHA-256 checksum, and quota
// before persisting a companion-transferred offline map region.
func (e *RoadstrLiteEngine) InstallMapPackage(raw []byte, expectedSHA256 string) (*OfflineMapPackage, error) {
	if len(raw) == 0 || len(raw) > maxMapPackageBytes {
		return nil, errors.New("invalid map package size")
	}
	sum := sha256.Sum256(raw)
	gotHex := hex.EncodeToString(sum[:])
	if expectedSHA256 != "" && !strings.EqualFold(expectedSHA256, gotHex) {
		return nil, errors.New("map package SHA-256 mismatch")
	}
	var pkg OfflineMapPackage
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return nil, fmt.Errorf("decode map package: %w", err)
	}
	if pkg.SchemaVersion != 1 || strings.TrimSpace(pkg.RegionID) == "" ||
		strings.ContainsAny(pkg.RegionID, "/\\.") || len(pkg.Nodes) < 2 || len(pkg.Edges) < 1 {
		return nil, errors.New("invalid offline map package metadata or graph")
	}
	if strings.TrimSpace(pkg.License) == "" || strings.TrimSpace(pkg.Attribution) == "" {
		return nil, errors.New("map package must include license and attribution")
	}
	pkg.SHA256 = gotHex
	pkg.SizeBytes = int64(len(raw))

	e.mu.Lock()
	defer e.mu.Unlock()
	var used int64
	for id, p := range e.packages {
		if id != pkg.RegionID {
			used += p.SizeBytes
		}
	}
	if used+pkg.SizeBytes > e.quotaBytes {
		return nil, errors.New("offline map storage quota exceeded")
	}
	if e.mapsDir != "" {
		if err := os.MkdirAll(e.mapsDir, 0o700); err != nil {
			return nil, err
		}
		if err := atomicWriteFile(filepath.Join(e.mapsDir, pkg.RegionID+".sbmap"), raw, 0o600); err != nil {
			return nil, err
		}
	}
	e.packages[pkg.RegionID] = &pkg
	return &pkg, nil
}

// SearchPOIs searches installed offline map packages locally with zero network access.
func (e *RoadstrLiteEngine) SearchPOIs(query, category string) []MapPOI {
	q := strings.ToLower(strings.TrimSpace(query))
	cat := strings.ToLower(strings.TrimSpace(category))
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []MapPOI
	for _, pkg := range e.packages {
		for _, poi := range pkg.POIs {
			if cat != "" && strings.ToLower(poi.Category) != cat {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(poi.Name), q) &&
				!strings.Contains(strings.ToLower(poi.Category), q) {
				continue
			}
			out = append(out, poi)
		}
	}
	return out
}

type astarItem struct {
	nodeID int
	fScore float64
	index  int
}

type astarPQ []*astarItem

func (pq astarPQ) Len() int           { return len(pq) }
func (pq astarPQ) Less(i, j int) bool { return pq[i].fScore < pq[j].fScore }
func (pq astarPQ) Swap(i, j int) {
	pq[i], pq[j] = pq[j], pq[i]
	pq[i].index = i
	pq[j].index = j
}
func (pq *astarPQ) Push(x any) {
	item := x.(*astarItem)
	item.index = len(*pq)
	*pq = append(*pq, item)
}
func (pq *astarPQ) Pop() any {
	old := *pq
	n := len(old)
	item := old[n-1]
	*pq = old[:n-1]
	return item
}

func edgeAllowed(edge MapEdge, profile RoutingProfile) bool {
	switch profile {
	case RouteCycling:
		return edge.CyclingOK
	case RouteHiking:
		return edge.HikingOK
	default:
		return edge.WalkingOK
	}
}

func bearingDegrees(lat1, lon1, lat2, lon2 float64) float64 {
	phi1 := lat1 * math.Pi / 180.0
	phi2 := lat2 * math.Pi / 180.0
	dLon := (lon2 - lon1) * math.Pi / 180.0
	y := math.Sin(dLon) * math.Cos(phi2)
	x := math.Cos(phi1)*math.Sin(phi2) - math.Sin(phi1)*math.Cos(phi2)*math.Cos(dLon)
	brng := math.Atan2(y, x) * 180.0 / math.Pi
	return math.Mod(brng+360.0, 360.0)
}

func maneuverFromTurnAngle(deltaDeg float64) string {
	// Normalize to (-180, 180]
	for deltaDeg > 180 {
		deltaDeg -= 360
	}
	for deltaDeg <= -180 {
		deltaDeg += 360
	}
	switch {
	case math.Abs(deltaDeg) < 22:
		return "straight"
	case deltaDeg >= 22 && deltaDeg < 55:
		return "slight-right"
	case deltaDeg >= 55 && deltaDeg < 130:
		return "right"
	case deltaDeg >= 130 && deltaDeg < 165:
		return "sharp-right"
	case deltaDeg <= -22 && deltaDeg > -55:
		return "slight-left"
	case deltaDeg <= -55 && deltaDeg > -130:
		return "left"
	case deltaDeg <= -130 && deltaDeg > -165:
		return "sharp-left"
	default:
		return "uturn"
	}
}

// ComputeRoute runs pure-Go offline A* routing over an installed `.sbmap` graph.
func (e *RoadstrLiteEngine) ComputeRoute(regionID string, startNodeID, goalNodeID int, profile RoutingProfile) (*OfflineRoute, error) {
	if _, err := parseRoutingProfile(string(profile)); err != nil {
		return nil, err
	}
	e.mu.Lock()
	pkg, ok := e.packages[regionID]
	e.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("offline map region %q not installed", regionID)
	}

	route, err := computeAStar(pkg, startNodeID, goalNodeID, profile)
	if err != nil {
		return nil, err
	}
	e.mu.Lock()
	e.activeRoute = route
	e.mu.Unlock()
	e.publishNavBanner(route)
	return route, nil
}

func computeAStar(pkg *OfflineMapPackage, startID, goalID int, profile RoutingProfile) (*OfflineRoute, error) {
	nodes := make(map[int]MapNode, len(pkg.Nodes))
	for _, n := range pkg.Nodes {
		nodes[n.ID] = n
	}
	startNode, okS := nodes[startID]
	goalNode, okG := nodes[goalID]
	if !okS || !okG {
		return nil, errors.New("start or destination node not found in offline map")
	}

	type adjEdge struct {
		to     int
		distM  float64
		street string
	}
	adj := make(map[int][]adjEdge, len(pkg.Nodes))
	for _, ed := range pkg.Edges {
		if !edgeAllowed(ed, profile) {
			continue
		}
		a, okA := nodes[ed.From]
		b, okB := nodes[ed.To]
		if !okA || !okB {
			continue
		}
		dist := ed.DistanceM
		if dist <= 0 {
			dist = haversineMeters(a.Lat, a.Lon, b.Lat, b.Lon)
		}
		adj[ed.From] = append(adj[ed.From], adjEdge{to: ed.To, distM: dist, street: ed.Name})
		if !ed.OneWay {
			adj[ed.To] = append(adj[ed.To], adjEdge{to: ed.From, distM: dist, street: ed.Name})
		}
	}

	gScore := map[int]float64{startID: 0}
	cameFrom := make(map[int]int)
	cameStreet := make(map[int]string)
	closed := make(map[int]bool)

	pq := &astarPQ{}
	heap.Init(pq)
	heap.Push(pq, &astarItem{nodeID: startID, fScore: haversineMeters(startNode.Lat, startNode.Lon, goalNode.Lat, goalNode.Lon)})

	found := false
	for pq.Len() > 0 {
		cur := heap.Pop(pq).(*astarItem).nodeID
		if cur == goalID {
			found = true
			break
		}
		if closed[cur] {
			continue
		}
		closed[cur] = true
		for _, nb := range adj[cur] {
			if closed[nb.to] {
				continue
			}
			tentative := gScore[cur] + nb.distM
			if prev, exists := gScore[nb.to]; !exists || tentative < prev {
				cameFrom[nb.to] = cur
				cameStreet[nb.to] = nb.street
				gScore[nb.to] = tentative
				nbNode := nodes[nb.to]
				f := tentative + haversineMeters(nbNode.Lat, nbNode.Lon, goalNode.Lat, goalNode.Lon)
				heap.Push(pq, &astarItem{nodeID: nb.to, fScore: f})
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("no offline %s route between node %d and %d", profile, startID, goalID)
	}

	// Reconstruct node sequence.
	var revIDs []int
	for cur := goalID; ; {
		revIDs = append(revIDs, cur)
		if cur == startID {
			break
		}
		cur = cameFrom[cur]
	}
	path := make([]MapNode, len(revIDs))
	for i := range revIDs {
		path[i] = nodes[revIDs[len(revIDs)-1-i]]
	}

	// Build turn-by-turn steps from bearing deltas.
	steps := make([]RouteStep, 0, len(path))
	totalDist := gScore[goalID]
	for i := 0; i < len(path); i++ {
		if i == len(path)-1 {
			steps = append(steps, RouteStep{
				NodeID: path[i].ID, Maneuver: "arrive", Street: cameStreet[path[i].ID],
				DistanceM: 0, Lat: path[i].Lat, Lon: path[i].Lon,
			})
			break
		}
		segDist := haversineMeters(path[i].Lat, path[i].Lon, path[i+1].Lat, path[i+1].Lon)
		maneuver := "straight"
		if i > 0 {
			inBrng := bearingDegrees(path[i-1].Lat, path[i-1].Lon, path[i].Lat, path[i].Lon)
			outBrng := bearingDegrees(path[i].Lat, path[i].Lon, path[i+1].Lat, path[i+1].Lon)
			maneuver = maneuverFromTurnAngle(outBrng - inBrng)
		}
		steps = append(steps, RouteStep{
			NodeID:    path[i].ID,
			Maneuver:  maneuver,
			Street:    cameStreet[path[i+1].ID],
			DistanceM: segDist,
			Lat:       path[i].Lat,
			Lon:       path[i].Lon,
		})
	}
	etaSec := totalDist / profileSpeedMPS(profile)
	etaMin := uint16(math.Max(1, math.Ceil(etaSec/60.0)))
	return &OfflineRoute{
		RegionID:       pkg.RegionID,
		Profile:        profile,
		DestinationID:  goalID,
		TotalDistanceM: totalDist,
		ETAMin:         etaMin,
		Path:           path,
		Steps:          steps,
	}, nil
}

// UpdateGNSSFix updates standalone watch position from native GNSS (never phone fallback),
// detects arrival or off-route (>35m), and automatically reroutes offline when off-route.
func (e *RoadstrLiteEngine) UpdateGNSSFix(lat, lon float64, hasFix bool) (*OfflineRoute, error) {
	e.mu.Lock()
	e.hasFix = hasFix
	if !hasFix {
		e.locSource = "unavailable"
		route := e.activeRoute
		e.mu.Unlock()
		return route, nil
	}
	e.locSource = "gnss"
	e.curLat = lat
	e.curLon = lon
	route := e.activeRoute
	if route == nil || len(route.Path) == 0 {
		e.mu.Unlock()
		return nil, nil
	}

	dest := route.Path[len(route.Path)-1]
	distToDest := haversineMeters(lat, lon, dest.Lat, dest.Lon)
	if distToDest <= arrivalThresholdM {
		route.Arrived = true
		route.OffRoute = false
		route.ActiveStepIdx = len(route.Steps) - 1
		e.mu.Unlock()
		e.publishNavBanner(route)
		return route, nil
	}

	// Find nearest path vertex & cross-track distance.
	nearestIdx := 0
	minDist := math.Inf(1)
	for i, n := range route.Path {
		d := haversineMeters(lat, lon, n.Lat, n.Lon)
		if d < minDist {
			minDist = d
			nearestIdx = i
		}
	}
	if minDist > offRouteThresholdM {
		route.OffRoute = true
		pkg := e.packages[route.RegionID]
		if pkg != nil {
			// Find nearest graph node and recalculate route completely offline!
			bestNodeID := -1
			bestD := math.Inf(1)
			for _, n := range pkg.Nodes {
				d := haversineMeters(lat, lon, n.Lat, n.Lon)
				if d < bestD {
					bestD = d
					bestNodeID = n.ID
				}
			}
			if bestNodeID >= 0 {
				if rerouted, err := computeAStar(pkg, bestNodeID, route.DestinationID, route.Profile); err == nil {
					rerouted.RerouteCount = route.RerouteCount + 1
					rerouted.OffRoute = true
					e.activeRoute = rerouted
					e.mu.Unlock()
					e.publishNavBanner(rerouted)
					return rerouted, nil
				}
			}
		}
		e.mu.Unlock()
		e.publishNavBanner(route)
		return route, nil
	}

	route.OffRoute = false
	route.ActiveStepIdx = min(nearestIdx, len(route.Steps)-1)
	e.mu.Unlock()
	e.publishNavBanner(route)
	return route, nil
}

func (e *RoadstrLiteEngine) publishNavBanner(route *OfflineRoute) {
	if e.rt == nil || e.rt.bus == nil || route == nil || len(route.Steps) == 0 {
		return
	}
	step := route.Steps[min(route.ActiveStepIdx, len(route.Steps)-1)]
	maneuver := step.Maneuver
	if route.Arrived {
		maneuver = "arrive"
	} else if route.OffRoute {
		maneuver = "off-route"
	}
	nextStreet := ""
	if route.ActiveStepIdx+1 < len(route.Steps) {
		nextStreet = route.Steps[route.ActiveStepIdx+1].Street
	}
	e.rt.bus.Publish(OSEvent{
		Topic:  "nav",
		Type:   "update",
		Source: "roadstr-lite",
		Payload: map[string]any{
			"new_step":    e.rt.navSteps.next(maneuver, 0, step.Street, uint32(math.Round(step.DistanceM))),
			"maneuver":    maneuver,
			"distance_m":  uint32(math.Round(step.DistanceM)),
			"eta_min":     uint32(route.ETAMin),
			"street":      step.Street,
			"next_street": nextStreet,
		},
	})
}

func (e *RoadstrLiteEngine) Status() RoadstrLiteStatus {
	e.mu.Lock()
	defer e.mu.Unlock()
	st := RoadstrLiteStatus{
		LocationSource: e.locSource,
		HasGNSSFix:     e.hasFix,
		Lat:            e.curLat,
		Lon:            e.curLon,
		InstalledMaps:  len(e.packages),
	}
	if e.activeRoute != nil {
		cp := *e.activeRoute
		st.ActiveRoute = &cp
	}
	return st
}

// RenderRouteMap2D renders a lightweight 2D circular OLED vector map of the offline graph,
// active calculated route, current GNSS fix, and explicit location source badge.
func (e *RoadstrLiteEngine) RenderRouteMap2D(c *Canvas) error {
	if c == nil {
		return errors.New("canvas nil")
	}
	e.mu.Lock()
	route := e.activeRoute
	var pkg *OfflineMapPackage
	if route != nil {
		pkg = e.packages[route.RegionID]
	}
	hasFix := e.hasFix
	locSrc := e.locSource
	curLat, curLon := e.curLat, e.curLon
	e.mu.Unlock()

	c.Clear(colorBlack)
	cx, cy := c.Width/2, c.Height/2
	outerR := min(cx, cy) - 6
	c.DrawArc(cx, cy, outerR, 4, 1.0, colorGreen)

	if route == nil || len(route.Path) < 2 {
		c.DrawTextCentered(cy-30, "ROADSTR LITE", 2, colorGreen)
		c.DrawTextCentered(cy+6, "NO ACTIVE ROUTE", 2, colorMuted)
		c.DrawTextCentered(cy+46, "LOC "+strings.ToUpper(locSrc), 1, colorMuted)
		return nil
	}

	// Fit route bounding box into central circular viewport.
	minLat, maxLat := route.Path[0].Lat, route.Path[0].Lat
	minLon, maxLon := route.Path[0].Lon, route.Path[0].Lon
	for _, n := range route.Path {
		minLat = min(minLat, n.Lat)
		maxLat = max(maxLat, n.Lat)
		minLon = min(minLon, n.Lon)
		maxLon = max(maxLon, n.Lon)
	}
	spanLat := max(0.0005, maxLat-minLat)
	spanLon := max(0.0005, maxLon-minLon)
	pad := float64(min(c.Width, c.Height)) * 0.24
	viewW := float64(c.Width) - 2*pad
	viewH := float64(c.Height) - 2*pad

	project := func(lat, lon float64) (int, int) {
		x := pad + ((lon-minLon)/spanLon)*viewW
		y := float64(c.Height) - pad - ((lat-minLat)/spanLat)*viewH
		return int(math.Round(x)), int(math.Round(y))
	}

	// Draw background road edges in dim gray.
	if pkg != nil {
		nMap := make(map[int]MapNode, len(pkg.Nodes))
		for _, n := range pkg.Nodes {
			nMap[n.ID] = n
		}
		for _, ed := range pkg.Edges {
			a, okA := nMap[ed.From]
			b, okB := nMap[ed.To]
			if !okA || !okB {
				continue
			}
			ax, ay := project(a.Lat, a.Lon)
			bx, by := project(b.Lat, b.Lon)
			drawCanvasLine(c, ax, ay, bx, by, 1, colorSurface)
		}
	}

	// Draw active route polyline in crisp Roadstr green.
	for i := 1; i < len(route.Path); i++ {
		ax, ay := project(route.Path[i-1].Lat, route.Path[i-1].Lon)
		bx, by := project(route.Path[i].Lat, route.Path[i].Lon)
		drawCanvasLine(c, ax, ay, bx, by, 3, colorGreen)
	}
	// Destination pin in orange.
	dx, dy := project(route.Path[len(route.Path)-1].Lat, route.Path[len(route.Path)-1].Lon)
	c.FillCircle(dx, dy, 6, colorOrange)

	// Current GNSS position marker.
	if hasFix {
		px, py := project(curLat, curLon)
		c.FillCircle(px, py, 5, colorWhite)
	}

	// Top maneuver + bottom source & ETA HUD.
	step := route.Steps[min(route.ActiveStepIdx, len(route.Steps)-1)]
	c.DrawTextCentered(36, strings.ToUpper(step.Maneuver), 2, colorWhite)
	c.DrawTextCentered(c.Height-52, fmt.Sprintf("%.0fM  ETA %dM", route.TotalDistanceM, route.ETAMin), 2, colorOrange)
	c.DrawTextCentered(c.Height-28, "SRC "+strings.ToUpper(locSrc), 1, colorMuted)
	return nil
}

func drawCanvasLine(c *Canvas, x0, y0, x1, y1, thickness int, col RGB) {
	dx := x1 - x0
	if dx < 0 {
		dx = -dx
	}
	dy := y1 - y0
	if dy < 0 {
		dy = -dy
	}
	sx := -1
	if x0 < x1 {
		sx = 1
	}
	sy := -1
	if y0 < y1 {
		sy = 1
	}
	err := dx - dy
	r := max(0, thickness/2)
	for {
		if r == 0 {
			if c.InCircle(x0, y0) {
				c.SetPixel(x0, y0, col)
			}
		} else {
			c.FillCircle(x0, y0, r, col)
		}
		if x0 == x1 && y0 == y1 {
			break
		}
		e2 := 2 * err
		if e2 > -dy {
			err -= dy
			x0 += sx
		}
		if e2 < dx {
			err += dx
			y0 += sy
		}
	}
}

func runNavCommand(out io.Writer, args []string, rt *osRuntime) error {
	if rt == nil || rt.nav == nil {
		return errors.New("roadstr-lite engine unavailable")
	}
	if len(args) == 0 || (len(args) == 1 && args[0] == "status") {
		st := rt.nav.Status()
		fmt.Fprintf(out, "RoadstrLite: loc_src=%s fix=%v maps=%d active_route=%v\n",
			st.LocationSource, st.HasGNSSFix, st.InstalledMaps, st.ActiveRoute != nil)
		if st.ActiveRoute != nil {
			fmt.Fprintf(out, "Route (%s/%s): %.0fm ETA=%dm steps=%d off_route=%v arrived=%v reroutes=%d\n",
				st.ActiveRoute.RegionID, st.ActiveRoute.Profile, st.ActiveRoute.TotalDistanceM,
				st.ActiveRoute.ETAMin, len(st.ActiveRoute.Steps), st.ActiveRoute.OffRoute,
				st.ActiveRoute.Arrived, st.ActiveRoute.RerouteCount)
		}
		return nil
	}
	switch args[0] {
	case "poi":
		query := ""
		if len(args) >= 2 {
			query = strings.Join(args[1:], " ")
		}
		pois := rt.nav.SearchPOIs(query, "")
		if len(pois) == 0 {
			fmt.Fprintln(out, "No offline POIs found.")
			return nil
		}
		for _, p := range pois {
			fmt.Fprintf(out, "%s [%s] (%.5f, %.5f)\n", p.Name, p.Category, p.Lat, p.Lon)
		}
		return nil
	case "route":
		if len(args) < 4 || len(args) > 5 {
			return errors.New("usage: nav route <region> <from_node> <to_node> [walking|cycling|hiking]")
		}
		var fromID, toID int
		if _, err := fmt.Sscanf(args[2], "%d", &fromID); err != nil {
			return errors.New("invalid from_node")
		}
		if _, err := fmt.Sscanf(args[3], "%d", &toID); err != nil {
			return errors.New("invalid to_node")
		}
		prof := RouteWalking
		if len(args) == 5 {
			var err error
			prof, err = parseRoutingProfile(args[4])
			if err != nil {
				return err
			}
		}
		route, err := rt.nav.ComputeRoute(args[1], fromID, toID, prof)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "Computed offline %s route: %.0fm ETA=%dm steps=%d\n",
			route.Profile, route.TotalDistanceM, route.ETAMin, len(route.Steps))
		return nil
	case "render":
		if len(args) != 2 {
			return errors.New("usage: nav render <output.ppm>")
		}
		c := newCanvas(defaultWatchSize, defaultWatchSize)
		if err := rt.nav.RenderRouteMap2D(c); err != nil {
			return err
		}
		if err := os.WriteFile(args[1], c.EncodePPM(), 0o600); err != nil {
			return err
		}
		fmt.Fprintf(out, "Rendered Roadstr Lite 2D map to %s\n", args[1])
		return nil
	default:
		return errors.New("usage: nav status | nav poi [query] | nav route <region> <from> <to> [profile] | nav render <ppm>")
	}
}
