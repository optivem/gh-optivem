package ui

import "github.com/optivem/gh-optivem/internal/kickoff"

// routesView is the part of the view with the use cases of the prototype.
type routesView struct {
	Routes *kickoff.Routes `json:"routes,omitempty"` // null when the prototype comes without them
	// RouteProblems say what is wrong with the routes, for the user.
	RouteProblems []string `json:"routeProblems,omitempty"`
}

func checkedRoutes(l kickoff.Layout) (routesView, error) {
	routes, problems, err := kickoff.CheckedRoutes(l)
	return routesView{routes, problems}, err
}
