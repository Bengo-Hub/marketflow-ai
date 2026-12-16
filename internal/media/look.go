package media

// The look of generated pictures, clips and posters (owner, 2026-12-03: "posters and generated
// video scenes so far are not so good"). Lessons from the reference work the owner shared (Forever
// brand films and key visuals, a distributor's phone clips, the Digitika UGC ad):
//   - one warm, soft light from one side (window light, low sun) and one sharp subject over a
//     softly blurred background read as a real, premium photo; flat even light reads as AI;
//   - a product is handled the way people use it (poured, squeezed, applied, held), upright, label
//     to camera, never floating or redrawn;
//   - a poster's product sits among its real ingredients or the things it is used with, on one
//     colour field that matches its pack, sharp, in the upper part, with the words' space calm.

// adLook is added to every generated advertising still.
const adLook = "Warm natural light from one side (window light indoors, low golden sun outdoors) with soft shadows; " +
	"one clear subject in sharp focus over a softly blurred background; eye-level camera; rich but true colours."

// productHandling is added to every generated clip that shows a product: it is used, not displayed.
const productHandling = "If a product is in the frame it stays upright with its label towards the camera and is used naturally by hands " +
	"(poured, squeezed, applied, opened or held), never floating, melting or changing shape."

// posterLook is added to every poster scene.
const posterLook = " Premium key-visual styling: the subject sharp in the upper two thirds, surrounded by its real ingredients or the things " +
	"it is used with, on one colour field that matches it, soft directional light with a gentle glow and shallow depth of field."
