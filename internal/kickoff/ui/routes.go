package ui

import "github.com/optivem/gh-optivem/internal/kickoff"

// routesView is the part of the view with the use cases of the prototype.
type routesView struct {
	Routes *kickoff.Routes `json:"routes,omitempty"` // null when the prototype comes without them
	// RouteProblems say what is wrong with the routes, for the user.
	RouteProblems []string `json:"routeProblems,omitempty"`
	recognizeView
}

func checkedRoutes(l kickoff.Layout) (routesView, error) {
	routes, problems, err := kickoff.CheckedRoutes(l)
	if err != nil {
		return routesView{}, err
	}
	about, err := recognized(l, routes)
	return routesView{routes, problems, about}, err
}
